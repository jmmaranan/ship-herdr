package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func (a *App) watchCoreEvents(ctx context.Context, evSub *hc.EventStream) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-evSub.Done():
			a.post(func() {
				a.handleCoreDisconnected(ctx, evSub)
			})
			return
		case notif, ok := <-evSub.Events():
			if !ok {
				a.post(func() {
					a.handleCoreDisconnected(ctx, evSub)
				})
				return
			}
			n := notif
			a.post(func() {
				a.applyCoreEvent(ctx, n)
				a.markDirty()
			})
		}
	}
}

func (a *App) handleCoreDisconnected(ctx context.Context, deadSub *hc.EventStream) {
	if a.quit || ctx.Err() != nil || a.evSub != deadSub {
		return
	}
	a.evSub = nil
	a.state.CoreConnected = false
	a.state.Reconnecting = true
	a.state.ReconnectAttempt = 1
	a.state.ReconnectError = ""
	a.reportRuntimeError("hc", "Disconnected from herdr-core — reconnecting…", nil, 5*time.Second)

	// Detach stale streams while keeping PaneVT buffers readable during reconnect.
	a.runtimesMu.Lock()
	for _, rt := range a.runtimes {
		rt.attaching = false
		rt.attachGen++
		if rt.stream != nil {
			_ = rt.stream.Close()
			rt.stream = nil
		}
	}
	a.runtimesMu.Unlock()

	if oldClient := a.currentClient(); oldClient != nil {
		go func() { _ = oldClient.Close() }()
	}
	a.markDirty()

	if a.reconnecting.CompareAndSwap(false, true) {
		a.safeGoFatal("reconnect", func() { a.reconnectLoop(ctx) })
	}
}

func (a *App) reconnectLoop(ctx context.Context) {
	defer a.reconnecting.Store(false)

	connectOpts := hc.ConnectOptions{
		Socket:   a.opts.Socket,
		Session:  a.opts.Session,
		HCBinary: a.opts.HCBinary,
		ExtraEnv: a.opts.ExtraEnv,
	}
	backoff := 250 * time.Millisecond
	maxBackoff := 5 * time.Second

	for attempt := 1; ; attempt++ {
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		// Stop if the user detached while waiting.
		quitCh := make(chan bool, 1)
		a.post(func() {
			if !a.quit {
				a.state.ReconnectAttempt = attempt
				a.markDirty()
			}
			quitCh <- a.quit
		})
		select {
		case q := <-quitCh:
			if q {
				return
			}
		case <-ctx.Done():
			return
		}

		attemptCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		newClient, err := hc.Connect(attemptCtx, connectOpts)
		if err != nil {
			cancel()
			errMsg := err.Error()
			a.post(func() {
				a.state.ReconnectError = errMsg
				a.markDirty()
			})
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		newSub, err := newClient.Subscribe(attemptCtx, hc.SubscribeParams{})
		if err != nil {
			cancel()
			_ = newClient.Close()
			errMsg := err.Error()
			a.post(func() {
				a.state.ReconnectError = errMsg
				a.markDirty()
			})
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		docRes, docErr := newClient.DocGet(attemptCtx, state.EffectiveDocName(), "")
		machines, _ := newClient.ListMachines(attemptCtx)
		templates, _ := newClient.ListTemplates(attemptCtx)
		herdrAppDocs := a.fetchAllHerdrAppDocs(attemptCtx, newClient, machines)
		cancel()

		done := make(chan struct{})
		a.post(func() {
			defer close(done)
			if a.quit {
				_ = newSub.Close()
				_ = newClient.Close()
				return
			}
			a.onReconnected(ctx, newClient, newSub, docRes, docErr == nil, machines, templates, herdrAppDocs)
		})
		select {
		case <-done:
		case <-ctx.Done():
		}
		return
	}
}

func (a *App) onReconnected(
	ctx context.Context,
	newClient *hc.Client,
	newSub *hc.EventStream,
	docRes hc.DocGetResult,
	haveDoc bool,
	machines []hc.MachineView,
	templates []hc.TemplateInfo,
	herdrAppDocs map[string]json.RawMessage,
) {
	a.setClient(newClient)
	a.evSub = newSub
	h := newClient.Hello()
	a.state.CoreInfo = h.Core
	a.state.CoreVersion = h.Version
	a.state.CoreConnected = true
	a.state.Reconnecting = false
	a.state.ReconnectAttempt = 0
	a.state.ReconnectError = ""
	a.state.EventSeq = newSub.Initial.Seq
	if haveDoc {
		a.state.DocVersion = docRes.Version
	}
	if machines != nil {
		a.state.Machines = machines
	}
	if templates != nil {
		a.state.Templates = templates
	}
	a.herdrAppDocs = herdrAppDocs
	a.lookedTurn = make(map[string]uint64)
	a.writtenSeen = make(map[string]uint64)
	a.writtenWhere = make(map[string]string)
	a.closingAddrs = make(map[string]bool)
	a.detachingAddrs = make(map[string]int)

	// Reconcile existing workspaces/tabs against the fresh live snapshot.
	a.state.ReconcileAfterReconnect(newSub.Initial.Terminals, herdrAppDocs)
	focusedAddr := ""
	if a.windowFocused {
		if _, _, fp := a.state.FocusedPane(); fp != nil {
			focusedAddr = fp.TerminalAddr
		}
	}
	a.state.SyncNotificationsFromLiveTerminals(focusedAddr)

	// Dispose old pane runtimes so fresh PaneVTs receive clean replay on re-attach.
	a.runtimesMu.Lock()
	closingRts := make([]*paneRuntime, 0, len(a.runtimes))
	for id, rt := range a.runtimes {
		closingRts = append(closingRts, rt)
		delete(a.runtimes, id)
	}
	a.runtimesMu.Unlock()
	for _, rt := range closingRts {
		if rt.stream != nil {
			_ = rt.stream.Close()
		}
		if rt.vt != nil {
			_ = rt.vt.Close()
		}
	}
	a.paneCache.Clear()

	// If every terminal ended while disconnected, spawn a fresh initial workspace shell.
	if len(a.state.Workspaces) == 0 {
		w, h := a.screen.Size()
		cols, rows := a.defaultPaneSize(w, h)
		spaceID := a.state.NewSharedSpaceID("")
		tabID := a.state.NewSharedTabID("")
		if term, err := a.spawnTerminalFor(ctx, a.opts.InitialCwd, "", spaceID, tabID, nil, "", cols, rows); err == nil {
			ws, tab, _ := a.state.AddWorkspace(filepath.Base(a.opts.InitialCwd), a.opts.InitialCwd, "", term.Address)
			if ws != nil {
				ws.SourceSpaceID = spaceID
			}
			if tab != nil {
				tab.SourceTabID = tabID
			}
		}
	}

	a.safeGoFatal("core-events", func() { a.watchCoreEvents(ctx, newSub) })
	a.pruneDeadSendQueues()
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
	a.evaluatePendingResumes(ctx, nil)
	a.state.SetToast("Reconnected to herdr-core", false, 3*time.Second)
	a.markDirty()
}

func (a *App) applyCoreEvent(ctx context.Context, n hc.EventNotification) {
	if n.Seq > 0 {
		a.state.EventSeq = n.Seq
	}
	switch n.Method {
	case "heartbeat":
		return
	case "missed":
		for i := range n.Terminals {
			t := n.Terminals[i]
			a.state.Terminals[t.Address] = &t
			a.tryAdoptTerminal(ctx, &t)
		}
		a.pruneDeadSendQueues()
		a.recomputeAndSync(ctx)
		a.syncWhereLabels()
		a.refreshHerdrAppDocs()
		return
	case "event":
		a.applySingleEvent(ctx, n)
	}
}

func (a *App) applySingleEvent(ctx context.Context, n hc.EventNotification) {
	switch n.Type {
	case "created", "restarted":
		var t hc.Terminal
		if err := json.Unmarshal(n.Data, &t); err != nil {
			return
		}
		addr := t.Address
		if addr == "" {
			addr = n.Terminal
		}
		t.Address = addr
		delete(a.closingAddrs, addr)
		a.state.Terminals[addr] = &t
		a.state.TouchTerminalActivity(addr, uint64(time.Now().UnixMilli()))
		if n.Type == "restarted" {
			if _, pane, ok := a.state.FindPaneByTerminal(addr); ok && pane != nil {
				pane.AgentSeenLive = false
				a.state.SetToast(fmt.Sprintf("%s recovered", addr), false, 2*time.Second)
				a.recomputeAndSync(ctx)
			}
			a.tryAdoptTerminal(ctx, &t)
			a.syncWhereLabels()
			a.scheduleRestartResumeEval(ctx, addr)
			return
		}
		a.tryAdoptTerminal(ctx, &t)
		a.syncWhereLabels()
		a.updatePaneAgentSession(addr)

	case "lost":
		var d struct {
			Reason   *string `json:"reason"`
			ExitCode *int32  `json:"exit_code"`
			Signal   *int32  `json:"signal"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Reason = d.Reason
			t.ExitCode = d.ExitCode
			t.Signal = d.Signal
			t.PID = nil
			t.Foreground = nil
		}
		if _, pane, ok := a.state.FindPaneByTerminal(n.Terminal); ok && pane != nil {
			pane.AgentSeenLive = false
		}

	case "keep":
		var d struct {
			Keep bool `json:"keep"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Keep = d.Keep
		}

	case "finished":
		var d struct {
			Reason     *string `json:"reason"`
			ExitCode   *int32  `json:"exit_code"`
			Signal     *int32  `json:"signal"`
			FinishedMs *uint64 `json:"finished_ms"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		isInteractiveShell := false
		if t := a.state.Terminals[n.Terminal]; t != nil {
			isInteractiveShell = t.Template == nil && programs.IsInteractiveShellArgv(t.Argv)
			t.State = "finished"
			t.Reason = d.Reason
			t.ExitCode = d.ExitCode
			t.Signal = d.Signal
			t.FinishedMs = d.FinishedMs
			t.Foreground = nil
		}
		a.onTerminalGone(n.Terminal)
		a.state.SyncTerminalNotificationState(n.Terminal)
		// Auto-close pane when killed/closed externally (e.g. tab closed in herdr-app), exited cleanly
		// (code 0), or when an interactive shell exits via `exit`/Ctrl+D (which may carry non-zero `$?`).
		shouldAutoClose := d.Reason != nil && (*d.Reason == "killed" || *d.Reason == "signaled" || *d.Reason == "closed" ||
			(*d.Reason == "exited" && ((d.ExitCode != nil && *d.ExitCode == 0) || isInteractiveShell)))
		if shouldAutoClose {
			a.autoCloseTerminalPanes(ctx, n.Terminal)
		}

	case "removed":
		delete(a.state.Terminals, n.Terminal)
		delete(a.state.LastActivityMs, n.Terminal)
		delete(a.lookedTurn, n.Terminal)
		delete(a.writtenSeen, n.Terminal)
		delete(a.writtenWhere, n.Terminal)
		delete(a.closingAddrs, n.Terminal)
		delete(a.lastAlertAt, n.Terminal)
		a.cancelOutputWatch(n.Terminal)
		a.onTerminalGone(n.Terminal)
		delete(a.failedFirstTasks, n.Terminal)
		a.state.SyncTerminalNotificationState(n.Terminal)
		a.autoCloseTerminalPanes(ctx, n.Terminal)
		a.scheduleSnoozeWake()

	case "status":
		var d struct {
			Status   *hc.Status            `json:"status"`
			StatusMs *uint64               `json:"status_ms"`
			Records  map[string]*hc.Status `json:"records"`
			Reported bool                  `json:"reported"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		t := a.state.Terminals[n.Terminal]
		if t == nil {
			return
		}
		prevState := ""
		if t.Status != nil {
			prevState = t.Status.State
		}
		nowMs := uint64(time.Now().UnixMilli())
		t.Status = d.Status
		t.Records = d.Records
		t.Reported = d.Reported
		a.state.TouchTerminalActivity(n.Terminal, nowMs)

		newState := ""
		statusKind := ""
		msg := ""
		if d.Status != nil {
			newState = d.Status.State
			statusKind = d.Status.Kind
			msg = d.Status.Message
		}
		switch {
		case d.StatusMs != nil:
			t.StatusMs = d.StatusMs
		case d.Status == nil:
			t.StatusMs = nil
		case newState != prevState || t.StatusMs == nil:
			ts := nowMs
			t.StatusMs = &ts
		}
		a.clearSnoozeSettleOnStatus(n.Terminal, prevState, newState)
		snoozed, _, _ := state.ParseSnoozeLabel(t, newState, time.Now())
		isSubAgent := t.Parent != nil && *t.Parent != ""
		_, hasSeenLabel := state.ParseSeenTurn(t)
		// For terminals using herdr.seen, `done` alerts are decided on the subsequent `turn` event
		// (per herdr-app/docs/labels.md). Blocked and error always auto-unsnooze and alert immediately.
		shouldAlert := !isSubAgent && !snoozed && newState != prevState &&
			(newState == "blocked" || newState == "error" || (newState == "done" && !hasSeenLabel))
		if shouldAlert {
			if loc, pane, ok := a.state.FindPaneByTerminal(n.Terminal); ok {
				seq := a.state.NextStatusSeq()
				pane.LastStatusChangeSeq = seq
				visible := a.isTerminalVisible(n.Terminal)
				if !visible || !a.windowFocused {
					summary := fmt.Sprintf("%s: %s", t.DisplayName(), newState)
					if msg != "" {
						summary += " — " + msg
					}
					a.state.PushRichNotification(buildRichNotification(a.state, loc, newState, statusKind, msg, summary))
					if !visible {
						a.state.SetToast(summary, newState == "error", time.Duration(a.cfg.ToastDurationMs)*time.Millisecond)
					}
				} else if a.windowFocused {
					pane.SeenSeq = seq
				}
				if !visible || !a.windowFocused {
					body := newState
					if msg != "" {
						body += " — " + msg
					}
					a.emitHostAlert(n.Terminal, t.DisplayName(), body)
				}
			}
		}
		a.state.SyncTerminalNotificationState(n.Terminal)
		a.syncSeenLabels()
		a.onTerminalStatusChanged(ctx, n.Terminal, prevState, newState)
		if prevState == "working" && newState != "working" {
			a.scheduleEventGitRefresh(ctx, a.workspaceForTerminal(n.Terminal), true)
		}

	case "turn":
		var d struct {
			Turn  uint64 `json:"turn"`
			State string `json:"state"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		t := a.state.Terminals[n.Terminal]
		if t == nil {
			return
		}
		prevTurn := t.Turn
		t.Turn = d.Turn
		a.state.TouchTerminalActivity(n.Terminal, uint64(time.Now().UnixMilli()))
		if d.Turn > prevTurn {
			a.scheduleEventGitRefresh(ctx, a.workspaceForTerminal(n.Terminal), true)
			a.onTerminalTurnAdvanced(ctx, n.Terminal, d.Turn)
		}
		visible := a.isTerminalVisible(n.Terminal)
		if a.windowFocused && visible {
			a.syncSeenLabels()
			return
		}
		// Unfocused pane or unfocused host window finished a new turn -> notify + host alert.
		isSubAgent := t.Parent != nil && *t.Parent != ""
		if !isSubAgent && d.Turn > prevTurn {
			st, _, _, _ := a.state.TerminalStatus(n.Terminal)
			if st == "" {
				st = d.State
			}
			snoozed, _, _ := state.ParseSnoozeLabel(t, st, time.Now())
			if loc, pane, ok := a.state.FindPaneByTerminal(n.Terminal); ok {
				seenTurn, hasSeen := state.ParseSeenTurn(t)
				if !hasSeen || d.Turn > seenTurn {
					pane.LastStatusChangeSeq = a.state.NextStatusSeq()
					if !snoozed {
						summary := fmt.Sprintf("%s: done", t.DisplayName())
						a.state.PushRichNotification(buildRichNotification(a.state, loc, "done", "", "", summary))
						if !visible {
							a.state.SetToast(summary, false, time.Duration(a.cfg.ToastDurationMs)*time.Millisecond)
						}
						a.emitHostAlert(n.Terminal, t.DisplayName(), "done")
					}
				}
			}
		}

	case "title":
		var d struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Title = d.Title
			a.state.TouchTerminalActivity(n.Terminal, uint64(time.Now().UnixMilli()))
		}

	case "labels":
		var d struct {
			Labels map[string]string `json:"labels"`
			Record *hc.Terminal      `json:"record"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if d.Record != nil {
			rec := *d.Record
			if rec.Address == "" {
				rec.Address = n.Terminal
			}
			a.state.Terminals[rec.Address] = &rec
			a.tryAdoptTerminal(ctx, &rec)
		} else if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Labels = d.Labels
			a.tryAdoptTerminal(ctx, t)
		}
		// Keep writtenSeen monotonic with echoed herdr.seen values from other clients,
		// and keep notification read/unread state in lockstep with herdr.seen.
		if t := a.state.Terminals[n.Terminal]; t != nil {
			if echoed, ok := state.ParseSeenTurn(t); ok {
				if prev, exists := a.writtenSeen[n.Terminal]; exists && echoed < prev {
					// Another client explicitly marked unread (lower write) -> honor it!
					a.writtenSeen[n.Terminal] = echoed
				}
				if t.Turn > echoed {
					if !a.state.HasUnreadNotification(n.Terminal) {
						a.state.EnsureUnreadNotification(n.Terminal)
					}
				} else {
					a.state.MarkTerminalNotificationsRead(n.Terminal)
					if _, pane, found := a.state.FindPaneByTerminal(n.Terminal); found && pane != nil {
						pane.SeenSeq = pane.LastStatusChangeSeq
					}
				}
			}
		}
		a.state.SyncTerminalNotificationState(n.Terminal)
		a.syncSeenLabels()
		a.scheduleSnoozeWake()
		a.updatePaneAgentSession(n.Terminal)

	case "size":
		var d struct {
			Cols uint16 `json:"cols"`
			Rows uint16 `json:"rows"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Cols = d.Cols
			t.Rows = d.Rows
		}
		if d.Cols > 0 && d.Rows > 0 {
			a.syncTerminalPTYSize(n.Terminal, int(d.Cols), int(d.Rows))
		}

	case "foreground":
		var fg *hc.Foreground
		if err := json.Unmarshal(n.Data, &fg); err != nil {
			return
		}
		if t := a.state.Terminals[n.Terminal]; t != nil {
			prevEffCwd := strings.TrimSpace(t.EffectiveCwd())
			t.Foreground = fg
			a.state.TouchTerminalActivity(n.Terminal, uint64(time.Now().UnixMilli()))
			var awaitingRestart bool
			var targetPane *state.Pane
			var owningWS *state.Workspace
			if loc, pane, ok := a.state.FindPaneByTerminal(n.Terminal); ok && pane != nil {
				targetPane = pane
				if loc.WorkspaceIdx >= 0 && loc.WorkspaceIdx < len(a.state.Workspaces) {
					owningWS = a.state.Workspaces[loc.WorkspaceIdx]
				}
				if fg != nil && fg.Cwd != "" {
					pane.LastKnownCwd = fg.Cwd
					if _, _, fp := a.state.FocusedPane(); fp != nil && fp.ID == pane.ID {
						a.syncDrawerWorkspace(ctx)
					}
				}
				awaitingRestart = pane.AwaitingRestartForeground
			}
			newEffCwd := strings.TrimSpace(t.EffectiveCwd())
			if owningWS != nil && newEffCwd != "" && newEffCwd != prevEffCwd {
				activeWS := a.state.CurrentWorkspace()
				isActive := activeWS != nil && activeWS.ID == owningWS.ID
				dir, machine := a.workspaceGitTarget(owningWS, isActive)
				targetKey := machine + "|" + dir
				if tr := a.ensureGitTracker(); tr.lastTarget[owningWS.ID] != targetKey {
					a.refreshWorkspaceGit(owningWS, isActive, true)
				}
			}
			if awaitingRestart && isTerminalAtBareShell(t) {
				targetPane.AwaitingRestartForeground = false
				a.evaluatePendingResumes(ctx, []string{n.Terminal})
			} else {
				a.updatePaneAgentSession(n.Terminal)
			}
		}

	case "doc":
		var d struct {
			Name    string `json:"name"`
			Version uint64 `json:"version"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if d.Name == state.HerdrAppDocName && a.currentClient() != nil {
			a.fetchHerdrAppDocAsync(ctx, n.Machine)
		}
	}
}

func (a *App) autoCloseTerminalPanes(ctx context.Context, addr string) {
	if addr == "" {
		return
	}
	for {
		loc, pane, ok := a.state.FindPaneByTerminal(addr)
		if !ok || pane == nil {
			return
		}
		hasOther := len(a.state.Workspaces) > 1 ||
			len(a.state.Workspaces[loc.WorkspaceIdx].Tabs) > 1 ||
			a.state.Workspaces[loc.WorkspaceIdx].Tabs[loc.TabIdx].Layout.PaneCount() > 1
		a.closePaneByLocation(ctx, loc, pane.ID)
		if !hasOther {
			// Very last pane in the last tab/workspace exited -> exit ship cleanly (tmux/zellij convention).
			a.quit = true
			return
		}
	}
}

func (a *App) fetchHerdrAppDocAsync(ctx context.Context, machine string) {
	c := a.currentClient()
	if c == nil {
		return
	}
	a.safeGoFatal("herdr-app-doc", func() {
		dctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		res, err := c.DocGet(dctx, state.HerdrAppDocName, machine)
		if err != nil || len(res.Value) == 0 || string(res.Value) == "null" {
			return
		}
		a.post(func() {
			a.herdrAppDocs[machine] = res.Value
			changed := a.state.SyncHerdrAppNames(machine, res.Value)
			pruned := a.state.PruneHerdrAppClosedTabs(machine, res.Value)
			for _, pid := range pruned {
				a.disposePaneRuntime(pid)
			}
			if len(pruned) > 0 {
				changed = true
				a.recomputeAndSync(ctx)
			}
			if changed {
				a.state.StateDirty = true
				a.syncWhereLabels()
				a.markDirty()
			}
		})
	})
}

func (a *App) refreshHerdrAppDocs() {
	if a.currentClient() == nil {
		return
	}
	bg := a.bgCtx()
	a.fetchHerdrAppDocAsync(bg, "")
	for _, mc := range a.state.Machines {
		if mc.Name != "" {
			a.fetchHerdrAppDocAsync(bg, mc.Name)
		}
	}
}
