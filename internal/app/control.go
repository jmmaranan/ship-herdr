package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

var controlStandbyPollInterval = 500 * time.Millisecond

// ControlSocketPath returns the Unix control socket path served by this App (empty if not serving).
func (a *App) ControlSocketPath() string {
	a.ctrlMu.Lock()
	p := a.ctrlSockPath
	a.ctrlMu.Unlock()
	return p
}

func (a *App) startControlServer(appCtx context.Context) {
	path := control.SocketPath(a.opts.Session, a.opts.Socket, a.opts.ControlSocket)
	var handler control.Handler
	handler = func(reqCtx context.Context, req control.Request) control.Response {
		return a.handleControlRequest(appCtx, reqCtx, path, handler, req)
	}
	srv, err := control.Listen(path, handler)
	if err == nil {
		a.ctrlMu.Lock()
		a.ctrlServer = srv
		a.ctrlSockPath = srv.Path()
		a.ctrlMu.Unlock()
		return
	}
	if !errors.Is(err, control.ErrAlreadyServing) {
		a.logDiagError("control-socket", "control socket listen failed", err)
		a.state.SetToast("control socket error: "+err.Error(), true, 6*time.Second)
		return
	}

	// If --takeover was requested, ask the current holder to gracefully release the control socket
	// and poll briefly to bind it immediately.
	takeoverFailed := false
	if a.opts.Takeover {
		if holder, acquired := a.tryTakeoverControlSocket(appCtx, path, handler); acquired {
			msg := "Took over control socket from previous ship instance"
			if holder.PID > 0 {
				msg = fmt.Sprintf("Took over control socket from ship pid %d", holder.PID)
				if holder.Version != "" {
					msg += fmt.Sprintf(" (%s)", holder.Version)
				}
			}
			a.state.SetToast(msg, false, 4*time.Second)
			return
		}
		takeoverFailed = true
	}

	// Another live ship instance currently owns this session's control socket.
	// Stay in lightweight standby so this instance automatically takes over if
	// the primary exits or is killed, and warn the user which instance holds the socket.
	a.startControlStandby(appCtx, path, handler, 0)
	a.probeControlHolderAsync(appCtx, path, takeoverFailed)
}

func (a *App) tryTakeoverControlSocket(appCtx context.Context, path string, handler control.Handler) (control.PingResult, bool) {
	var holder control.PingResult
	deadline := time.Now().Add(3 * time.Second)
	for attempt := 0; attempt < 5 && time.Now().Before(deadline); attempt++ {
		rctx, cancel := context.WithTimeout(appCtx, 1500*time.Millisecond)
		rep, err := control.Send(rctx, path, control.Request{Op: "release"})
		cancel()
		if err != nil {
			// Holder may be mid-close (listener closed before flock released); fall through to
			// the brief poll loop so we bind as soon as flock unlocks.
		} else if !rep.OK {
			// Holder refused (e.g. older ship version that doesn't support `release`).
			return holder, false
		} else if attempt == 0 {
			_ = json.Unmarshal(rep.Data, &holder)
		}

		// Poll briefly for the holder to finish closing its listener and releasing flock.
		// If another standby instance races in and claims the socket first, loop and ask it to release too.
		waitUntil := time.Now().Add(400 * time.Millisecond)
		if waitUntil.After(deadline) {
			waitUntil = deadline
		}
		for time.Now().Before(waitUntil) {
			if appCtx.Err() != nil {
				return holder, false
			}
			srv, lerr := control.Listen(path, handler)
			if lerr == nil {
				a.ctrlMu.Lock()
				if a.ctrlStopped || appCtx.Err() != nil {
					a.ctrlMu.Unlock()
					_ = srv.Close()
					return holder, false
				}
				a.ctrlServer = srv
				a.ctrlSockPath = srv.Path()
				a.ctrlMu.Unlock()
				return holder, true
			}
			if !errors.Is(lerr, control.ErrAlreadyServing) {
				return holder, false
			}
			select {
			case <-appCtx.Done():
				return holder, false
			case <-time.After(15 * time.Millisecond):
			}
		}
	}
	return holder, false
}

func (a *App) startControlStandby(appCtx context.Context, path string, handler control.Handler, initialDelay time.Duration) {
	a.ctrlMu.Lock()
	if a.ctrlStopped || appCtx.Err() != nil {
		a.ctrlMu.Unlock()
		return
	}
	if a.ctrlCancel != nil {
		a.ctrlMu.Unlock()
		return
	}
	ctrlCtx, ctrlCancel := context.WithCancel(appCtx)
	ctrlDone := make(chan struct{})
	a.ctrlCancel = ctrlCancel
	a.ctrlDone = ctrlDone
	a.ctrlMu.Unlock()

	a.safeGoFatal("control-standby", func() {
		defer close(ctrlDone)
		defer ctrlCancel()
		if initialDelay > 0 {
			timer := time.NewTimer(initialDelay)
			select {
			case <-ctrlCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		ticker := time.NewTicker(controlStandbyPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctrlCtx.Done():
				return
			case <-ticker.C:
				srv, err := control.Listen(path, handler)
				if err != nil {
					if errors.Is(err, control.ErrAlreadyServing) {
						continue
					}
					return
				}
				a.ctrlMu.Lock()
				if a.ctrlStopped || ctrlCtx.Err() != nil {
					a.ctrlMu.Unlock()
					_ = srv.Close()
					return
				}
				a.ctrlServer = srv
				a.ctrlSockPath = srv.Path()
				a.ctrlCancel = nil
				a.ctrlDone = nil
				a.ctrlMu.Unlock()
				a.post(func() {
					a.state.SetToast("Control socket acquired", false, 3*time.Second)
					a.markDirty()
				})
				return
			}
		}
	})
}

func (a *App) releaseControlServer(appCtx context.Context, path string, handler control.Handler) {
	select {
	case <-appCtx.Done():
		return
	case <-time.After(25 * time.Millisecond):
	}
	a.ctrlMu.Lock()
	if a.ctrlStopped || appCtx.Err() != nil || a.ctrlServer == nil {
		a.ctrlMu.Unlock()
		return
	}
	srv := a.ctrlServer
	a.ctrlServer = nil
	a.ctrlSockPath = ""
	a.ctrlMu.Unlock()

	_ = srv.Close()
	a.post(func() {
		a.state.SetToast("Control socket handed off to another ship instance", false, 5*time.Second)
		a.markDirty()
	})
	delay := 4 * controlStandbyPollInterval
	if delay < 200*time.Millisecond {
		delay = 200 * time.Millisecond
	}
	a.startControlStandby(appCtx, path, handler, delay)
}

func formatControlHolderWarning(holder control.PingResult, takeoverFailed bool) string {
	who := "another ship instance"
	if holder.PID > 0 {
		var details []string
		if holder.Version != "" {
			details = append(details, holder.Version)
		}
		if holder.StartedAt > 0 {
			details = append(details, "started "+time.Unix(holder.StartedAt, 0).Format("15:04"))
		}
		if len(details) > 0 {
			who = fmt.Sprintf("ship pid %d (%s)", holder.PID, strings.Join(details, ", "))
		} else {
			who = fmt.Sprintf("ship pid %d", holder.PID)
		}
	}
	if takeoverFailed {
		return fmt.Sprintf("Takeover failed: %s still holds control socket — stop it to reclaim", who)
	}
	return fmt.Sprintf("Standby: control socket held by %s — use --takeover to claim", who)
}

func (a *App) probeControlHolderAsync(appCtx context.Context, path string, takeoverFailed bool) {
	a.safeGoFatal("control-probe", func() {
		pctx, cancel := context.WithTimeout(appCtx, 1500*time.Millisecond)
		rep, err := control.Send(pctx, path, control.Request{Op: "ping"})
		cancel()
		var holder control.PingResult
		if err == nil && rep.OK {
			_ = json.Unmarshal(rep.Data, &holder)
		}
		msg := formatControlHolderWarning(holder, takeoverFailed)
		a.post(func() {
			if a.ControlSocketPath() != "" {
				return
			}
			a.state.SetToast(msg, true, 12*time.Second)
			a.markDirty()
		})
	})
}

func (a *App) handleControlRequest(appCtx, reqCtx context.Context, path string, handler control.Handler, req control.Request) control.Response {
	// Worktree commands run potentially slow git/SSH/setup_cmd operations; run them off the
	// main UI event loop and hop onto the UI loop only for fast state reads/mutations.
	if req.Op == "do" && strings.HasPrefix(req.Command, "worktree.") {
		return a.handleWorktreeControlRequest(appCtx, reqCtx, req)
	}
	if req.Op == "do" && (req.Command == "ui.prompt" || req.Command == "ui.pick") {
		return a.handleInteractivePromptControlRequest(appCtx, reqCtx, req)
	}
	if req.Op == "do" && (req.Command == "agent.send" || req.Command == "agent.inbox") {
		return a.handleSendControlRequest(appCtx, reqCtx, req)
	}
	resCh := make(chan control.Response, 1)
	a.post(func() {
		if a.quit {
			resCh <- control.Response{OK: false, Error: "ship is shutting down"}
			return
		}
		var resp control.Response
		switch req.Op {
		case "ping":
			resp = a.handleControlPing(req)
		case "release":
			resp = a.handleControlPing(req)
			go a.releaseControlServer(appCtx, path, handler)
		case "ls":
			resp = control.Response{OK: true, Data: a.buildLSSnapshot()}
		case "status":
			resp = control.Response{OK: true, Data: a.buildStatusSnapshot()}
		case "do":
			resp = a.handleControlDo(appCtx, req)
		default:
			resp = control.Response{OK: false, Error: fmt.Sprintf("unknown control op %q", req.Op)}
		}
		a.markDirty()
		resCh <- resp
	})

	select {
	case resp := <-resCh:
		return resp
	case <-reqCtx.Done():
		return control.Response{OK: false, Error: "control request timed out"}
	case <-appCtx.Done():
		return control.Response{OK: false, Error: "ship stopped"}
	}
}

func (a *App) handleControlPing(req control.Request) control.Response {
	hasTerm := false
	if req.CallerTerminal != "" {
		_, _, hasTerm = a.state.FindPaneByTerminal(req.CallerTerminal)
	}
	var startedUnix int64
	if !a.startedAt.IsZero() {
		startedUnix = a.startedAt.Unix()
	}
	return control.Response{
		OK: true,
		Data: control.PingResult{
			PID:         os.Getpid(),
			Version:     a.opts.Version,
			StartedAt:   startedUnix,
			Session:     a.opts.Session,
			HasTerminal: hasTerm,
		},
	}
}

func (a *App) buildStatusSnapshot() control.StatusSnapshot {
	var startedUnix int64
	if !a.startedAt.IsZero() {
		startedUnix = a.startedAt.Unix()
	}
	snap := control.StatusSnapshot{
		PID:              os.Getpid(),
		Version:          a.opts.Version,
		StartedAt:        startedUnix,
		ControlSocket:    a.ControlSocketPath(),
		CoreVersion:      a.state.CoreVersion,
		CoreConnected:    a.state.CoreConnected,
		Reconnecting:     a.state.Reconnecting,
		Mode:             modeString(a.state),
		LayoutMode:       a.state.LayoutMode,
		PanelOrientation: a.state.PanelOrientation,
		PanelVertical:    a.geom.PanelVertical,
		PanelSwapped:     a.state.PanelSwapped,
		PanelZoom:        a.state.EffectivePanelZoom(),
		MobileActive:     a.geom.IsMobile,
		MobileInboxOpen:  a.state.MobileInboxOpen,
		DrawerOpen:       a.state.Drawer.Open,
		DrawerTab:        drawerTabString(a.state.Drawer.Tab),
		DrawerPanelMode:  a.state.Drawer.PanelMode,
		SidebarVisible:   a.state.SidebarVisible,
		SidebarPanelMode: a.state.SidebarPanelMode,
		SidebarWidth:     a.state.SidebarWidth,
		WindowFocused:    a.windowFocused,
		WorkspaceCount:   len(a.state.Workspaces),
		Notifications:    len(a.state.Notifications),
		UnreadAlerts:     a.state.UnreadNotificationCount(),
		QueuedMessages:   a.totalSendQueueCount(),
	}
	if a.state.Modal != nil && a.state.Modal.Kind != state.ModalNone {
		snap.Modal = modalString(a.state.Modal.Kind)
	}
	ws, tab, pane := a.state.FocusedPane()
	if ws != nil {
		snap.ActiveWorkspace = ws.Name
		snap.ActiveWorkspaceID = ws.ID
		snap.ActiveWorkspaceIndex = a.state.ActiveWorkspace + 1
		snap.ActiveTabIndex = ws.ActiveTab + 1
	}
	if tab != nil {
		snap.ActiveTab = a.state.TabDisplayName(tab)
		snap.Zoomed = tab.Zoomed
		snap.Broadcast = tab.Broadcast
	}
	if pane != nil {
		snap.FocusedPane = fmt.Sprintf("p%d", pane.ID)
		snap.FocusedTerminal = pane.TerminalAddr
		if t := a.state.Terminals[pane.TerminalAddr]; t != nil {
			prog := programs.Resolve(t)
			snap.FocusedProgram = prog.Name
			word, _, _, _, _ := state.EffectiveTerminalStatus(t, pane)
			snap.FocusedStatus = word
		}
	}
	return snap
}

func modeString(st *state.AppState) string {
	if st == nil {
		return "normal"
	}
	switch st.Mode {
	case state.ModePrefix:
		return "prefix"
	case state.ModeCopy:
		return "copy"
	case state.ModeResize:
		return "resize"
	default:
		if st.IsSidebarFocused() {
			return "navigate"
		}
		if st.IsDrawerFocused() {
			return "drawer"
		}
		return "normal"
	}
}

func drawerTabString(tab int) string {
	if tab == int(ui.DrawerTabChanges) {
		return "changes"
	}
	return "files"
}

func modalString(k state.ModalKind) string {
	switch k {
	case state.ModalNavigator:
		return "navigator"
	case state.ModalHelp:
		return "help"
	case state.ModalSettings:
		return "settings"
	case state.ModalInput:
		return "input"
	case state.ModalConfirm:
		return "confirm"
	case state.ModalNewWorkspace:
		return "new_workspace"
	case state.ModalMachines:
		return "machines"
	case state.ModalWorktrees:
		return "worktrees"
	case state.ModalNewWorktree:
		return "new_worktree"
	case state.ModalLauncher:
		return "launcher"
	case state.ModalPalette:
		return "palette"
	case state.ModalPaneTransfer:
		return "pane_transfer"
	case state.ModalUpdate:
		return "update"
	case state.ModalShipMenu:
		return "ship_menu"
	case state.ModalCoreHealth:
		return "core_health"
	case state.ModalBoard:
		return "board"
	case state.ModalReport:
		return "report"
	case state.ModalInbox:
		return "inbox"
	default:
		return ""
	}
}

func (a *App) handleControlDo(ctx context.Context, req control.Request) control.Response {
	args := req.Args
	if args == nil {
		args = map[string]any{}
	}

	callerLoc, callerPane, hasCaller := a.state.FindPaneByTerminal(req.CallerTerminal)

	resolveWS := func(key string) (int, error) {
		if raw := argString(args, key); raw != "" {
			return a.state.ResolveWorkspaceIndexStrict(raw)
		}
		if idx, ok := argInt(args, "index"); ok {
			if idx >= 1 && idx <= len(a.state.Workspaces) {
				return idx - 1, nil
			}
			return -1, fmt.Errorf("workspace index %d out of range", idx)
		}
		if hasCaller {
			return callerLoc.WorkspaceIdx, nil
		}
		if len(a.state.Workspaces) > 0 {
			return a.state.ActiveWorkspace, nil
		}
		return -1, errors.New("no active workspace")
	}

	resolvePane := func() (state.PaneLocation, *state.Pane, error) {
		if p := argString(args, "pane"); p != "" {
			if loc, pane, ok := a.state.ResolvePaneTarget(p); ok {
				return loc, pane, nil
			}
			return state.PaneLocation{}, nil, fmt.Errorf("pane %q not found", p)
		}
		if term := argString(args, "terminal"); term != "" {
			if loc, pane, ok := a.state.ResolvePaneTarget(term); ok {
				return loc, pane, nil
			}
			return state.PaneLocation{}, nil, fmt.Errorf("terminal %q is not mounted in a pane", term)
		}
		if hasCaller && callerPane != nil {
			return callerLoc, callerPane, nil
		}
		ws, tab, pane := a.state.FocusedPane()
		if ws == nil || tab == nil || pane == nil {
			return state.PaneLocation{}, nil, errors.New("no focused pane")
		}
		return state.PaneLocation{
			WorkspaceIdx: a.state.ActiveWorkspace,
			TabIdx:       ws.ActiveTab,
			PaneID:       pane.ID,
			TerminalAddr: pane.TerminalAddr,
		}, pane, nil
	}

	switch req.Command {
	case "space.new":
		return a.ctrlSpaceNew(ctx, args, hasCaller, callerPane)

	case "space.select":
		q := argString(args, "id")
		if q == "" {
			q = argString(args, "name")
		}
		var idx int
		var err error
		if q != "" {
			idx, err = a.state.ResolveWorkspaceIndexStrict(q)
		} else if n, hasIdx := argInt(args, "index"); hasIdx {
			if n >= 1 && n <= len(a.state.Workspaces) {
				idx = n - 1
			} else {
				err = fmt.Errorf("workspace index %d out of range (1..%d)", n, len(a.state.Workspaces))
			}
		} else {
			err = errors.New("workspace not found")
		}
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		a.state.SwitchWorkspace(idx)
		a.recomputeAndSync(ctx)
		ws := a.state.Workspaces[idx]
		return control.Response{OK: true, Data: map[string]any{"workspace": ws.ID, "name": ws.Name, "index": idx + 1}}

	case "space.rename":
		name := strings.TrimSpace(argString(args, "name"))
		if name == "" {
			return control.Response{OK: false, Error: "space.rename requires non-empty --name"}
		}
		wsIdx, err := resolveWS("id")
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		a.state.RenameWorkspace(wsIdx, name)
		a.syncWhereLabels()
		return control.Response{OK: true, Data: map[string]any{"workspace": a.state.Workspaces[wsIdx].ID, "name": name}}

	case "space.pin":
		wsIdx, err := resolveWS("id")
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		pinned := argBool(args, "pinned", true)
		a.state.SetWorkspacePinned(wsIdx, pinned)
		a.recomputeAndSync(ctx)
		ws := a.state.Workspaces[wsIdx]
		return control.Response{OK: true, Data: map[string]any{"workspace": ws.ID, "name": ws.Name, "pinned": ws.Pinned}}

	case "space.close":
		wsIdx, err := resolveWS("id")
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		keep := argBool(args, "keep", false)
		wsID := a.state.Workspaces[wsIdx].ID
		a.closeWorkspaceNow(ctx, wsIdx, !keep, false)
		return control.Response{OK: true, Data: map[string]any{"closed": wsID, "killed_terminals": !keep}}

	case "tab.new":
		return a.ctrlTabNew(ctx, args, hasCaller, callerLoc, callerPane)

	case "tab.select":
		wsIdx := a.state.ActiveWorkspace
		if sp := argString(args, "space"); sp != "" {
			var err error
			wsIdx, err = a.state.ResolveWorkspaceIndexStrict(sp)
			if err != nil {
				return control.Response{OK: false, Error: err.Error()}
			}
		}
		if wsIdx < 0 || wsIdx >= len(a.state.Workspaces) {
			return control.Response{OK: false, Error: "no active workspace"}
		}
		q := argString(args, "id")
		if q == "" {
			q = argString(args, "name")
		}
		var tabIdx int
		var err error
		if q != "" {
			tabIdx, err = a.state.ResolveTabIndexStrict(wsIdx, q)
		} else if n, hasIdx := argInt(args, "index"); hasIdx {
			if n >= 1 && n <= len(a.state.Workspaces[wsIdx].Tabs) {
				tabIdx = n - 1
			} else {
				err = fmt.Errorf("tab index %d out of range (1..%d)", n, len(a.state.Workspaces[wsIdx].Tabs))
			}
		} else {
			err = errors.New("tab not found")
		}
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		a.state.SwitchWorkspace(wsIdx)
		a.state.SwitchTab(tabIdx)
		a.recomputeAndSync(ctx)
		tab := a.state.Workspaces[wsIdx].Tabs[tabIdx]
		return control.Response{OK: true, Data: map[string]any{"tab": tab.ID, "name": a.state.TabDisplayName(tab), "index": tabIdx + 1}}

	case "tab.rename":
		if _, exists := args["name"]; !exists {
			return control.Response{OK: false, Error: "tab.rename requires --name"}
		}
		name := argString(args, "name")
		wsIdx, tabIdx, err := a.resolveTabTarget(args, hasCaller, callerLoc)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		a.state.RenameTab(wsIdx, tabIdx, name)
		a.syncWhereLabels()
		tab := a.state.Workspaces[wsIdx].Tabs[tabIdx]
		return control.Response{OK: true, Data: map[string]any{"tab": tab.ID, "name": a.state.TabDisplayName(tab)}}

	case "tab.close":
		wsIdx, tabIdx, err := a.resolveTabTarget(args, hasCaller, callerLoc)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		keep := argBool(args, "keep", false)
		tabID := a.state.Workspaces[wsIdx].Tabs[tabIdx].ID
		a.closeTabNow(ctx, wsIdx, tabIdx, !keep, false)
		return control.Response{OK: true, Data: map[string]any{"closed": tabID, "killed_terminals": !keep}}

	case "tab.next":
		if !a.state.NextTab() {
			return control.Response{OK: false, Error: "no other tab to switch to"}
		}
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}

	case "tab.prev":
		if !a.state.PrevTab() {
			return control.Response{OK: false, Error: "no other tab to switch to"}
		}
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}

	case "tab.move":
		by, ok := argInt(args, "by")
		if !ok || by == 0 {
			return control.Response{OK: false, Error: "tab.move requires non-zero --by"}
		}
		step := 1
		if by < 0 {
			step = -1
			by = -by
		}
		moved := false
		for i := 0; i < by; i++ {
			if a.state.MoveTab(step) {
				moved = true
			}
		}
		if moved {
			a.syncWhereLabels()
		}
		return control.Response{OK: true, Data: map[string]any{"moved": moved}}

	case "tab.broadcast":
		tab := a.state.CurrentTab()
		if tab == nil || tab.Layout == nil {
			return control.Response{OK: false, Error: "no active tab"}
		}
		mode := strings.ToLower(strings.TrimSpace(argString(args, "mode")))
		switch mode {
		case "", "toggle":
			a.toggleTabBroadcast(ctx)
		case "on", "true":
			if tab.Layout.PaneCount() <= 1 {
				return control.Response{OK: false, Error: "split panes first to enable broadcast"}
			}
			if tab.Zoomed {
				return control.Response{OK: false, Error: "unzoom tab before enabling broadcast"}
			}
			tab.Broadcast = true
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
		case "off", "false":
			tab.Broadcast = false
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
		default:
			return control.Response{OK: false, Error: fmt.Sprintf("invalid broadcast mode %q (want on|off|toggle)", mode)}
		}
		return control.Response{OK: true, Data: map[string]any{"broadcast": tab.Broadcast, "panes": tab.Layout.PaneCount()}}

	case "pane.split":
		return a.ctrlPaneSplit(ctx, args, resolvePane)

	case "pane.focus", "agent.focus":
		return a.ctrlFocus(ctx, args)

	case "pane.rename":
		if _, exists := args["name"]; !exists {
			return control.Response{OK: false, Error: "pane.rename requires --name"}
		}
		_, pane, err := resolvePane()
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		name := strings.TrimSpace(argString(args, "name"))
		if pane.TerminalAddr != "" && a.state.Terminals[pane.TerminalAddr] != nil {
			_ = a.renameAgent(pane.TerminalAddr, name, false)
		} else {
			pane.CustomName = name
			a.state.StateDirty = true
		}
		return control.Response{OK: true, Data: map[string]any{"pane": fmt.Sprintf("p%d", pane.ID), "terminal": pane.TerminalAddr, "name": pane.CustomName}}

	case "pane.close":
		loc, pane, err := resolvePane()
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		keep := argBool(args, "keep", false)
		addr := pane.TerminalAddr
		pid := pane.ID
		a.closePaneByLocationWithKill(ctx, loc, pid, !keep)
		return control.Response{OK: true, Data: map[string]any{"closed": fmt.Sprintf("p%d", pid), "terminal": addr, "killed_terminal": !keep}}

	case "pane.zoom":
		mode := strings.ToLower(strings.TrimSpace(argString(args, "mode")))
		normMode := ""
		switch mode {
		case "", "toggle":
			normMode = "toggle"
		case "on", "true", "1":
			normMode = "on"
		case "off", "false", "0":
			normMode = "off"
		default:
			return control.Response{OK: false, Error: fmt.Sprintf("invalid zoom mode %q (want on|off|toggle)", mode)}
		}
		target := strings.ToLower(strings.TrimSpace(argString(args, "target")))
		switch target {
		case "sidebar", "spaces", "herd":
			if a.geom.IsMobile && normMode != "off" {
				return control.Response{OK: false, Error: "panel zoom is only available in desktop layout"}
			}
			a.setPanelZoom(ctx, "sidebar", normMode)
			tabZoomed := false
			if tab := a.state.CurrentTab(); tab != nil {
				tabZoomed = tab.Zoomed
			}
			return control.Response{OK: true, Data: map[string]any{"zoomed": tabZoomed, "panel_zoom": a.state.EffectivePanelZoom()}}
		case "drawer", "files", "changes":
			if a.geom.IsMobile && normMode != "off" {
				return control.Response{OK: false, Error: "panel zoom is only available in desktop layout"}
			}
			a.setPanelZoom(ctx, "drawer", normMode)
			tabZoomed := false
			if tab := a.state.CurrentTab(); tab != nil {
				tabZoomed = tab.Zoomed
			}
			return control.Response{OK: true, Data: map[string]any{"zoomed": tabZoomed, "panel_zoom": a.state.EffectivePanelZoom()}}
		case "", "pane":
			tab := a.state.CurrentTab()
			if tab == nil {
				return control.Response{OK: false, Error: "no active tab"}
			}
			switch normMode {
			case "toggle":
				tab.Zoomed = !tab.Zoomed
			case "on":
				tab.Zoomed = true
			case "off":
				tab.Zoomed = false
			}
			if tab.Zoomed {
				a.clearPanelZoom()
			}
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
			return control.Response{OK: true, Data: map[string]any{"zoomed": tab.Zoomed, "panel_zoom": a.state.EffectivePanelZoom()}}
		default:
			return control.Response{OK: false, Error: fmt.Sprintf("invalid zoom target %q (want pane|sidebar|drawer)", target)}
		}

	case "pane.go":
		dir, err := parseNavDir(argString(args, "direction"))
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		a.focusDir(ctx, dir)
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}

	case "pane.swap":
		dir, err := parseNavDir(argString(args, "direction"))
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		a.swapDir(ctx, dir)
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}

	case "pane.break":
		loc, pane, err := resolvePane()
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		_, _, fp := a.state.FocusedPane()
		srcFocused := fp != nil && fp.ID == loc.PaneID
		focus := argBool(args, "focus", srcFocused)
		newTab, movedPane, dstLoc, ok := a.state.BreakPaneToTabWithFocus(loc, focus)
		if !ok || newTab == nil || movedPane == nil {
			return control.Response{OK: false, Error: "pane is already in its own tab"}
		}
		dstWS := a.state.Workspaces[dstLoc.WorkspaceIdx]
		a.syncPaneHierarchyLabels(movedPane.TerminalAddr, dstWS, newTab)
		a.syncWhereLabels()
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: map[string]any{
			"workspace": dstWS.Name,
			"tab":       a.state.TabDisplayName(newTab),
			"tab_id":    newTab.ID,
			"tab_index": dstLoc.TabIdx + 1,
			"pane":      fmt.Sprintf("p%d", pane.ID),
			"terminal":  pane.TerminalAddr,
			"focused":   focus,
		}}

	case "pane.move":
		loc, pane, err := resolvePane()
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		_, _, fp := a.state.FocusedPane()
		srcFocused := fp != nil && fp.ID == loc.PaneID
		focus := argBool(args, "focus", srcFocused)
		splitDir := layout.SplitVertical
		if d := strings.ToLower(strings.TrimSpace(argString(args, "direction"))); d != "" {
			switch d {
			case "v", "vert", "vertical", "right", "left":
				splitDir = layout.SplitVertical
			case "h", "horiz", "horizontal", "down", "bottom", "up":
				splitDir = layout.SplitHorizontal
			default:
				return control.Response{OK: false, Error: fmt.Sprintf("invalid direction %q (want vertical|horizontal)", d)}
			}
		}
		newTabFlag := argBool(args, "new_tab", false)
		spaceArg := strings.TrimSpace(argString(args, "space"))
		tabArg := strings.TrimSpace(argString(args, "tab"))
		toArg := strings.TrimSpace(argString(args, "to"))

		dstWSIdx := loc.WorkspaceIdx
		dstTabIdx := -1
		if spaceArg != "" {
			idx, err := a.state.ResolveWorkspaceIndexStrict(spaceArg)
			if err != nil {
				return control.Response{OK: false, Error: err.Error()}
			}
			dstWSIdx = idx
		}
		if tabArg != "" {
			idx, err := a.state.ResolveTabIndexStrict(dstWSIdx, tabArg)
			if err != nil {
				return control.Response{OK: false, Error: err.Error()}
			}
			dstTabIdx = idx
		}
		if toArg != "" && tabArg == "" {
			low := strings.ToLower(toArg)
			switch {
			case strings.HasPrefix(low, "ws:") || strings.HasPrefix(low, "space:"):
				rawWS := strings.TrimSpace(toArg[strings.IndexByte(toArg, ':')+1:])
				idx, err := a.state.ResolveWorkspaceIndexStrict(rawWS)
				if err != nil {
					return control.Response{OK: false, Error: err.Error()}
				}
				dstWSIdx = idx
				newTabFlag = true
			case strings.HasPrefix(low, "tab:"):
				rawTab := strings.TrimSpace(toArg[4:])
				idx, err := a.state.ResolveTabIndexStrict(dstWSIdx, rawTab)
				if err != nil {
					return control.Response{OK: false, Error: err.Error()}
				}
				dstTabIdx = idx
			default:
				tabIdx, tabErr := a.state.ResolveTabIndexStrict(dstWSIdx, toArg)
				if tabErr == nil && !newTabFlag {
					dstTabIdx = tabIdx
				} else if tabErr != nil && strings.Contains(tabErr.Error(), "ambiguous") && !newTabFlag {
					return control.Response{OK: false, Error: tabErr.Error()}
				} else if wi, wsErr := a.state.ResolveWorkspaceIndexStrict(toArg); wsErr == nil {
					dstWSIdx = wi
					if newTabFlag || dstTabIdx < 0 {
						newTabFlag = true
					}
				} else if wsErr != nil && strings.Contains(wsErr.Error(), "ambiguous") {
					return control.Response{OK: false, Error: wsErr.Error()}
				} else if ploc, _, ok := a.state.ResolvePaneTarget(toArg); ok {
					dstWSIdx = ploc.WorkspaceIdx
					dstTabIdx = ploc.TabIdx
				} else {
					return control.Response{OK: false, Error: fmt.Sprintf("destination %q not found (expected tab, workspace, or pane)", toArg)}
				}
			}
		}

		if newTabFlag || (spaceArg != "" && dstTabIdx < 0) {
			newTab, dstLoc, ok := a.state.MovePaneToNewTabWithFocus(loc, dstWSIdx, focus)
			if !ok || newTab == nil {
				return control.Response{OK: false, Error: "cannot move solo pane to new tab in same workspace"}
			}
			dstWS := a.state.Workspaces[dstLoc.WorkspaceIdx]
			a.syncPaneHierarchyLabels(pane.TerminalAddr, dstWS, newTab)
			a.syncWhereLabels()
			a.recomputeAndSync(ctx)
			return control.Response{OK: true, Data: map[string]any{
				"workspace": dstWS.Name,
				"tab":       a.state.TabDisplayName(newTab),
				"tab_id":    newTab.ID,
				"tab_index": dstLoc.TabIdx + 1,
				"pane":      fmt.Sprintf("p%d", pane.ID),
				"terminal":  pane.TerminalAddr,
				"new_tab":   true,
				"focused":   focus,
			}}
		}
		if dstTabIdx < 0 {
			return control.Response{OK: false, Error: "pane.move requires --to, --tab, or --space"}
		}
		dstLoc, ok := a.state.MovePaneToTabWithFocus(loc, dstWSIdx, dstTabIdx, splitDir, focus)
		if !ok {
			return control.Response{OK: false, Error: "could not move pane into destination tab (already in that tab?)"}
		}
		dstWS := a.state.Workspaces[dstLoc.WorkspaceIdx]
		dstTab := dstWS.Tabs[dstLoc.TabIdx]
		a.syncPaneHierarchyLabels(pane.TerminalAddr, dstWS, dstTab)
		a.syncWhereLabels()
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: map[string]any{
			"workspace": dstWS.Name,
			"tab":       a.state.TabDisplayName(dstTab),
			"tab_id":    dstTab.ID,
			"tab_index": dstLoc.TabIdx + 1,
			"pane":      fmt.Sprintf("p%d", pane.ID),
			"terminal":  pane.TerminalAddr,
			"direction": string(splitDir),
			"focused":   focus,
		}}

	case "pane.stack":
		return a.ctrlPaneStack(ctx, args, resolvePane)
	case "pane.unstack":
		return a.ctrlPaneUnstack(ctx, args, resolvePane)
	case "pane.join":
		srcTarget := strings.TrimSpace(argString(args, "source"))
		if srcTarget == "" {
			srcTarget = strings.TrimSpace(argString(args, "pane"))
		}
		if srcTarget == "" {
			srcTarget = strings.TrimSpace(argString(args, "terminal"))
		}
		if srcTarget == "" {
			return control.Response{OK: false, Error: "pane.join requires --source <pane|terminal>"}
		}
		splitDir := layout.SplitVertical
		if d := strings.ToLower(strings.TrimSpace(argString(args, "direction"))); d != "" {
			switch d {
			case "v", "vert", "vertical", "right", "left":
				splitDir = layout.SplitVertical
			case "h", "horiz", "horizontal", "down", "bottom", "up":
				splitDir = layout.SplitHorizontal
			default:
				return control.Response{OK: false, Error: fmt.Sprintf("invalid direction %q (want vertical|horizontal)", d)}
			}
		}
		srcLoc, srcPane, ok := a.state.ResolvePaneTarget(srcTarget)
		if !ok || srcPane == nil {
			// Fall back to mounting a live unmounted terminal (e.g. closed with --keep) into the active tab.
			if addr, found := a.state.ResolveTerminalAddress(srcTarget); found {
				if t := a.state.Terminals[addr]; t != nil && t.IsLive() {
					dstWS, dstTab, _ := a.state.FocusedPane()
					if dstWS == nil || dstTab == nil {
						return control.Response{OK: false, Error: "no active tab to join into"}
					}
					newPane := a.state.SplitFocusedPane(splitDir, addr)
					if newPane == nil {
						return control.Response{OK: false, Error: "cannot mount unmounted terminal into current tab"}
					}
					a.clearDetachedFlag(addr)
					a.syncPaneHierarchyLabels(addr, dstWS, dstTab)
					a.syncWhereLabels()
					a.recomputeAndSync(ctx)
					return control.Response{OK: true, Data: map[string]any{
						"workspace": dstWS.Name,
						"tab":       a.state.TabDisplayName(dstTab),
						"tab_id":    dstTab.ID,
						"tab_index": dstWS.ActiveTab + 1,
						"pane":      fmt.Sprintf("p%d", newPane.ID),
						"terminal":  addr,
						"direction": string(splitDir),
					}}
				}
			}
			return control.Response{OK: false, Error: fmt.Sprintf("source pane %q not found", srcTarget)}
		}
		dstLoc, ok := a.state.JoinPaneIntoCurrentTab(srcLoc, splitDir)
		if !ok {
			return control.Response{OK: false, Error: "cannot join pane (already in current tab?)"}
		}
		dstWS := a.state.Workspaces[dstLoc.WorkspaceIdx]
		dstTab := dstWS.Tabs[dstLoc.TabIdx]
		a.syncPaneHierarchyLabels(srcPane.TerminalAddr, dstWS, dstTab)
		a.syncWhereLabels()
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: map[string]any{
			"workspace": dstWS.Name,
			"tab":       a.state.TabDisplayName(dstTab),
			"tab_index": dstLoc.TabIdx + 1,
			"pane":      fmt.Sprintf("p%d", srcPane.ID),
			"terminal":  srcPane.TerminalAddr,
			"direction": string(splitDir),
		}}

	case "pane.layout":
		preset, err := a.applyPaneLayoutPreset(ctx, argString(args, "preset"))
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		return control.Response{OK: true, Data: map[string]any{"preset": preset}}

	case "agent.next":
		if !a.state.CycleAgent(+1) {
			return control.Response{OK: false, Error: "no agents to cycle"}
		}
		a.recomputeAndSync(ctx)
		a.syncWhereLabels()
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}

	case "agent.prev":
		if !a.state.CycleAgent(-1) {
			return control.Response{OK: false, Error: "no agents to cycle"}
		}
		a.recomputeAndSync(ctx)
		a.syncWhereLabels()
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}

	case "agent.alert":
		if !a.state.OpenLatestNotification() {
			return control.Response{OK: false, Error: "no pending notifications"}
		}
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}

	case "agent.pin":
		addr, err := a.resolveTerminalTarget(args, hasCaller, callerPane)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		pinned := argBool(args, "pinned", true)
		if err := a.setTerminalPinned(addr, pinned); err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		return control.Response{OK: true, Data: map[string]any{"terminal": addr, "pinned": pinned}}

	case "agent.unread":
		addr, err := a.resolveTerminalTarget(args, hasCaller, callerPane)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		mode := strings.TrimSpace(argString(args, "mode"))
		if mode == "" {
			if _, hasUnread := args["unread"]; hasUnread {
				if argBool(args, "unread", true) {
					mode = "unread"
				} else {
					mode = "read"
				}
			} else {
				mode = "unread"
			}
		}
		finalUnread, _, err := a.applyTerminalReadUnread(addr, mode, true)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		return control.Response{OK: true, Data: map[string]any{"terminal": addr, "unread": finalUnread}}

	case "agent.rename":
		if _, exists := args["name"]; !exists {
			return control.Response{OK: false, Error: "agent.rename requires --name"}
		}
		addr, err := a.resolveTerminalTarget(args, hasCaller, callerPane)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		name := strings.TrimSpace(argString(args, "name"))
		if err := a.renameAgent(addr, name, true); err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		return control.Response{OK: true, Data: map[string]any{"terminal": addr, "name": name}}

	case "agent.resume":
		target := strings.TrimSpace(argString(args, "terminal"))
		if target == "" {
			target = strings.TrimSpace(argString(args, "id"))
		}
		if target != "" {
			dispatched, err := a.resumePaneAgent(ctx, target)
			if err != nil {
				return control.Response{OK: false, Error: err.Error()}
			}
			resumed := []string{}
			if dispatched {
				resumed = []string{target}
			}
			return control.Response{OK: true, Data: map[string]any{"resumed": resumed, "skipped": 0}}
		}
		resumed, skipped := a.resumeAllPendingAgents(ctx)
		if resumed == nil {
			resumed = []string{}
		}
		return control.Response{OK: true, Data: map[string]any{"resumed": resumed, "skipped": skipped}}

	case "agent.resume_clear":
		target := strings.TrimSpace(argString(args, "terminal"))
		if target == "" {
			target = strings.TrimSpace(argString(args, "id"))
		}
		clearAll := argBool(args, "all", false)
		if target != "" && clearAll {
			return control.Response{OK: false, Error: "agent.resume_clear: cannot combine terminal with all=true"}
		}
		if target == "" && !clearAll {
			return control.Response{OK: false, Error: "agent.resume_clear: specify terminal or all=true"}
		}
		if target != "" {
			addr, err := a.clearPaneResumeMetadata(target)
			if err != nil {
				return control.Response{OK: false, Error: err.Error()}
			}
			a.state.SetToast("Cleared resume metadata for "+addr, false, 2500*time.Millisecond)
			return control.Response{OK: true, Data: map[string]any{"cleared": []string{addr}}}
		}
		cleared := a.clearAllResumeMetadata()
		if cleared == nil {
			cleared = []string{}
		}
		if len(cleared) > 0 {
			a.state.SetToast(fmt.Sprintf("Cleared resume metadata for %d pane(s)", len(cleared)), false, 2500*time.Millisecond)
		}
		return control.Response{OK: true, Data: map[string]any{"cleared": cleared}}

	case "agent.send":
		out, _ := a.handleAgentSendSync(ctx, req)
		return outcomeToControlResponse(out)

	case "agent.inbox":
		resp, _ := a.handleAgentInboxSync(ctx, req)
		return resp

	case "app.report_issue":
		crashOnly := argBool(args, "crash", false)
		title := argString(args, "title")
		troubleshoot := argBool(args, "troubleshoot", false)
		agentKey := strings.TrimSpace(argString(args, "agent"))
		if agentKey != "" && !troubleshoot {
			return control.Response{OK: false, Error: "app.report_issue: agent requires troubleshoot=true"}
		}
		a.openReportModalWithOptions(ctx, crashOnly, title)
		if troubleshoot {
			if err := a.startTroubleshootFromReport(ctx, a.state.Modal, agentKey); err != nil {
				return control.Response{OK: false, Error: err.Error()}
			}
			picking := a.state.Modal != nil &&
				a.state.Modal.Kind == state.ModalReport &&
				a.state.Modal.Report != nil &&
				a.state.Modal.Report.PickingAgent
			return control.Response{OK: true, Data: map[string]any{
				"picking_agent": picking,
				"launched":      !picking,
				"modal":         a.buildStatusSnapshot().Modal,
			}}
		}
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}

	case "ui.sidebar":
		mode := strings.ToLower(strings.TrimSpace(argString(args, "mode")))
		_, hasGroup := args["group"]
		_, hasSort := args["sort"]
		_, hasDir := args["dir"]
		_, hasAtt := args["attention_only"]
		hasViewArg := hasGroup || hasSort || hasDir || hasAtt

		// Validate all arguments before mutating state.
		nextVisible := a.state.SidebarVisible
		nextInbox := a.state.MobileInboxOpen
		if mode != "" || !hasViewArg {
			switch mode {
			case "", "toggle":
				if a.geom.IsMobile {
					nextInbox = !a.state.MobileInboxOpen
				} else {
					nextVisible = !a.state.SidebarVisible
				}
			case "show", "on", "true", "1":
				if a.geom.IsMobile {
					nextInbox = true
				} else {
					nextVisible = true
				}
			case "hide", "off", "false", "0":
				if a.geom.IsMobile {
					nextInbox = false
				} else {
					nextVisible = false
				}
			default:
				return control.Response{OK: false, Error: fmt.Sprintf("invalid sidebar mode %q (want show|hide|toggle)", mode)}
			}
		}
		nextGroup := a.state.SidebarGroupBy
		if hasGroup {
			g := strings.ToLower(strings.TrimSpace(argString(args, "group")))
			if g != "type" && g != "agent" && g != "machine" && g != "none" {
				return control.Response{OK: false, Error: fmt.Sprintf("invalid sidebar group %q (want type|agent|machine|none)", g)}
			}
			nextGroup = g
		}
		nextSort := a.state.SidebarSortBy
		nextDir := a.state.SidebarSortDir
		if hasSort {
			s := strings.ToLower(strings.TrimSpace(argString(args, "sort")))
			if s != "attention" && s != "updated" && s != "name" {
				return control.Response{OK: false, Error: fmt.Sprintf("invalid sidebar sort %q (want attention|updated|name)", s)}
			}
			nextSort = s
			if !hasDir {
				if s == "name" {
					nextDir = "asc"
				} else {
					nextDir = "desc"
				}
			}
		}
		if hasDir {
			d := strings.ToLower(strings.TrimSpace(argString(args, "dir")))
			if d != "asc" && d != "desc" {
				return control.Response{OK: false, Error: fmt.Sprintf("invalid sidebar dir %q (want asc|desc)", d)}
			}
			nextDir = d
		}
		nextAtt := a.state.SidebarAttentionOnly
		if hasAtt {
			nextAtt = argBool(args, "attention_only", false)
		}

		if a.geom.IsMobile {
			a.state.MobileInboxOpen = nextInbox
			if nextInbox {
				a.state.FocusDockPane(state.DockSpacesPaneID)
				a.state.SelectedWorkspace = a.state.ActiveWorkspace
			} else if a.state.IsSidebarFocused() {
				a.state.ClearDockFocus()
			}
		} else {
			if !nextVisible && a.state.EffectivePanelZoom() == "sidebar" {
				a.clearPanelZoom()
			}
			a.state.SidebarVisible = nextVisible
			if !nextVisible && a.state.IsSidebarFocused() {
				a.state.ClearDockFocus()
			}
		}
		if hasViewArg {
			a.state.SidebarGroupBy = nextGroup
			a.cfg.SidebarGroupBy = nextGroup
			a.state.SidebarSortBy = nextSort
			a.cfg.SidebarSortBy = nextSort
			a.state.SidebarSortDir = nextDir
			a.cfg.SidebarSortDir = nextDir
			a.state.SidebarAttentionOnly = nextAtt
			a.cfg.SidebarAttentionOnly = nextAtt
			a.state.SidebarAgentScroll = 0
			a.state.SelectedAgentRow = 0
		}
		a.state.StateDirty = true
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: map[string]any{
			"sidebar_visible":   a.state.SidebarVisible,
			"mobile_active":     a.geom.IsMobile,
			"mobile_inbox_open": a.state.MobileInboxOpen,
			"group":             a.state.SidebarGroupBy,
			"sort":              a.state.SidebarSortBy,
			"dir":               a.state.SidebarSortDir,
			"attention_only":    a.state.SidebarAttentionOnly,
		}}

	case "ui.layout":
		mode := strings.ToLower(strings.TrimSpace(argString(args, "mode")))
		switch mode {
		case "":
			switch a.state.LayoutMode {
			case "auto":
				mode = "mobile"
			case "mobile":
				mode = "desktop"
			default:
				mode = "auto"
			}
		case "auto", "desktop", "mobile":
		default:
			return control.Response{OK: false, Error: fmt.Sprintf("invalid layout mode %q (want auto|desktop|mobile)", mode)}
		}
		a.cfg.LayoutMode = mode
		a.state.LayoutMode = mode
		if mode == "desktop" {
			a.state.MobileInboxOpen = false
			if a.state.IsSidebarFocused() {
				a.returnFocusToTerminal()
			}
		}
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: map[string]any{
			"layout_mode":   a.state.LayoutMode,
			"mobile_active": a.geom.IsMobile,
		}}

	case "ui.drawer":
		mode := strings.ToLower(strings.TrimSpace(argString(args, "mode")))
		tabArg := strings.ToLower(strings.TrimSpace(argString(args, "tab")))
		panelModeArg := strings.ToLower(strings.TrimSpace(argString(args, "panel_mode")))
		refresh := argBool(args, "refresh", false)
		_, hasHistoryArg := args["history"]
		historyArg := argBool(args, "history", false)
		if panelModeArg != "" {
			switch panelModeArg {
			case "split", "tabbed":
				a.state.Drawer.PanelMode = panelModeArg
				a.cfg.DrawerPanelMode = panelModeArg
			case "toggle":
				a.toggleDrawerPanelMode(ctx)
			default:
				return control.Response{OK: false, Error: fmt.Sprintf("invalid panel_mode %q (want split|tabbed|toggle)", panelModeArg)}
			}
		}
		if w, ok := argInt(args, "width"); ok {
			if w < 28 {
				w = 28
			}
			if w > 120 {
				w = 120
			}
			a.state.Drawer.Width = w
			a.cfg.DrawerWidth = w
		}
		targetTab := ui.DrawerTab(a.state.Drawer.Tab)
		hasTab := false
		switch tabArg {
		case "":
		case "files", "file":
			targetTab = ui.DrawerTabFiles
			hasTab = true
		case "changes", "change", "diff", "git":
			targetTab = ui.DrawerTabChanges
			hasTab = true
		case "history", "hist", "log":
			targetTab = ui.DrawerTabChanges
			hasTab = true
			hasHistoryArg = true
			historyArg = true
		default:
			return control.Response{OK: false, Error: fmt.Sprintf("invalid drawer tab %q (want files, changes, or history)", tabArg)}
		}
		if hasHistoryArg && targetTab != ui.DrawerTabChanges && !hasTab {
			targetTab = ui.DrawerTabChanges
			hasTab = true
		}
		switch mode {
		case "hide", "close", "off":
			a.closeDrawer(ctx)
		case "show", "open", "on":
			a.openDrawerTab(ctx, targetTab, false)
			if hasHistoryArg && a.state.Drawer.Open {
				a.toggleDrawerHistory(ctx, historyArg)
			}
			if refresh {
				a.refreshDrawer(ctx, false)
			}
		case "toggle":
			a.openDrawerTab(ctx, targetTab, true)
			if hasHistoryArg && a.state.Drawer.Open {
				a.toggleDrawerHistory(ctx, historyArg)
			}
			if refresh && a.state.Drawer.Open {
				a.refreshDrawer(ctx, false)
			}
		case "":
			if hasTab {
				a.openDrawerTab(ctx, targetTab, false)
			} else if !a.state.Drawer.Open && panelModeArg == "" {
				a.openDrawerTab(ctx, targetTab, false)
			} else {
				a.recomputeAndSync(ctx)
			}
			if hasHistoryArg && a.state.Drawer.Open {
				a.toggleDrawerHistory(ctx, historyArg)
			}
			if refresh && a.state.Drawer.Open {
				a.refreshDrawer(ctx, false)
			}
		default:
			return control.Response{OK: false, Error: fmt.Sprintf("invalid drawer mode %q (want open|close|toggle)", mode)}
		}
		return control.Response{OK: true, Data: map[string]any{
			"drawer_open":  a.state.Drawer.Open,
			"drawer_tab":   drawerTabString(a.state.Drawer.Tab),
			"history_mode": a.state.Drawer.HistoryMode,
			"panel_mode":   a.state.Drawer.PanelMode,
			"width":        a.state.Drawer.Width,
		}}

	case "ui.panels":
		if orient := strings.ToLower(strings.TrimSpace(argString(args, "orientation"))); orient != "" {
			switch orient {
			case "auto", "horizontal", "vertical":
				a.state.PanelOrientation = orient
				a.cfg.PanelOrientation = orient
			case "cycle", "rotate":
				a.rotatePanels(ctx)
			default:
				return control.Response{OK: false, Error: fmt.Sprintf("invalid orientation %q (want auto|horizontal|vertical|cycle)", orient)}
			}
		}
		if rawSwap, hasSwap := args["swap"]; hasSwap {
			switch v := rawSwap.(type) {
			case bool:
				a.state.PanelSwapped = v
				a.cfg.PanelSwapped = v
			case string:
				switch strings.ToLower(strings.TrimSpace(v)) {
				case "true", "on", "1":
					a.state.PanelSwapped = true
					a.cfg.PanelSwapped = true
				case "false", "off", "0":
					a.state.PanelSwapped = false
					a.cfg.PanelSwapped = false
				case "toggle", "":
					a.state.PanelSwapped = !a.state.PanelSwapped
					a.cfg.PanelSwapped = a.state.PanelSwapped
				default:
					return control.Response{OK: false, Error: fmt.Sprintf("invalid swap %q (want true|false|toggle)", v)}
				}
			}
		}
		if sm := strings.ToLower(strings.TrimSpace(argString(args, "sidebar_mode"))); sm != "" {
			switch sm {
			case "split", "tabbed":
				a.state.SidebarPanelMode = sm
				a.cfg.SidebarPanelMode = sm
			case "toggle":
				if a.state.SidebarPanelMode == "tabbed" {
					a.state.SidebarPanelMode = "split"
				} else {
					a.state.SidebarPanelMode = "tabbed"
				}
				a.cfg.SidebarPanelMode = a.state.SidebarPanelMode
			default:
				return control.Response{OK: false, Error: fmt.Sprintf("invalid sidebar_mode %q (want split|tabbed|toggle)", sm)}
			}
		}
		if dm := strings.ToLower(strings.TrimSpace(argString(args, "drawer_mode"))); dm != "" {
			switch dm {
			case "split", "tabbed":
				a.state.Drawer.PanelMode = dm
				a.cfg.DrawerPanelMode = dm
			case "toggle":
				if a.state.Drawer.PanelMode == "tabbed" {
					a.state.Drawer.PanelMode = "split"
				} else {
					a.state.Drawer.PanelMode = "tabbed"
				}
				a.cfg.DrawerPanelMode = a.state.Drawer.PanelMode
			default:
				return control.Response{OK: false, Error: fmt.Sprintf("invalid drawer_mode %q (want split|tabbed|toggle)", dm)}
			}
		}
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: map[string]any{
			"panel_orientation":  a.state.PanelOrientation,
			"panel_vertical":     a.geom.PanelVertical,
			"panel_swapped":      a.state.PanelSwapped,
			"sidebar_panel_mode": a.state.SidebarPanelMode,
			"drawer_panel_mode":  a.state.Drawer.PanelMode,
		}}

	case "ui.recipe":
		return a.ctrlRecipe(ctx, args)

	case "worktree.list":
		return a.ctrlWorktreeList(ctx, args, hasCaller, callerLoc, callerPane)

	case "worktree.new":
		return a.ctrlWorktreeNew(ctx, args, hasCaller, callerLoc, callerPane)

	case "worktree.remove":
		return a.ctrlWorktreeRemove(ctx, args, hasCaller, callerLoc, callerPane)

	case "worktree.prune":
		return a.ctrlWorktreePrune(ctx, args, hasCaller, callerLoc, callerPane)

	case "ui.toast":
		msg := strings.TrimSpace(argString(args, "message"))
		if msg == "" {
			return control.Response{OK: false, Error: "ui.toast requires non-empty --message"}
		}
		isErr := argBool(args, "error", false)
		ms := a.cfg.ToastDurationMs
		if n, ok := argInt(args, "ms"); ok && n > 0 {
			ms = n
		}
		a.state.SetToast(msg, isErr, time.Duration(ms)*time.Millisecond)
		return control.Response{OK: true, Data: map[string]any{"message": msg, "error": isErr, "ms": ms}}

	case "ui.notifications":
		action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
		filter := strings.ToLower(strings.TrimSpace(argString(args, "filter")))
		if filter == "all" {
			filter = ""
		}
		switch action {
		case "", "list":
			list := a.state.FilteredNotifications(filter, "")
			type notifItem struct {
				ID        uint64 `json:"id"`
				Terminal  string `json:"terminal"`
				Name      string `json:"name"`
				Workspace string `json:"workspace,omitempty"`
				Status    string `json:"status"`
				Message   string `json:"message,omitempty"`
				Summary   string `json:"summary"`
				Read      bool   `json:"read"`
			}
			out := make([]notifItem, 0, len(list))
			for _, n := range list {
				liveStatus, _, liveMsg := a.state.NotificationLiveStatus(n)
				termName, wsName := a.state.NotificationLiveNames(n)
				out = append(out, notifItem{
					ID:        n.ID,
					Terminal:  n.Target.TerminalAddr,
					Name:      termName,
					Workspace: wsName,
					Status:    liveStatus,
					Message:   liveMsg,
					Summary:   n.Summary,
					Read:      n.Read,
				})
			}
			return control.Response{OK: true, Data: map[string]any{
				"total":         len(a.state.Notifications),
				"unread":        a.state.UnreadNotificationCount(),
				"notifications": out,
			}}
		case "open":
			a.openBoardModal()
			return control.Response{OK: true, Data: map[string]any{"opened": true, "modal": "board", "unread": a.state.UnreadNotificationCount()}}
		case "clear":
			a.clearNotificationsAndSyncSeen()
			return control.Response{OK: true, Data: map[string]any{"cleared": true}}
		default:
			return control.Response{OK: false, Error: fmt.Sprintf("invalid ui.notifications action %q (want list|open|clear)", action)}
		}

	default:
		return control.Response{OK: false, Error: fmt.Sprintf("unknown command %q (run `ship commands` for available commands)", req.Command)}
	}
}

func (a *App) ctrlRecipe(ctx context.Context, args map[string]any) control.Response {
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	if action == "" {
		action = "list"
	}
	switch action {
	case "list", "ls":
		recipes := a.cfg.Recipes
		if recipes == nil {
			recipes = []config.RecipeConfig{}
		}
		return control.Response{OK: true, Data: map[string]any{
			"action":  "list",
			"recipes": recipes,
		}}

	case "run", "launch":
		name := strings.TrimSpace(argString(args, "name"))
		if name == "" {
			return control.Response{OK: false, Error: "ui.recipe run requires --name"}
		}
		rec, ok := a.cfg.FindRecipe(name)
		if !ok {
			// Reload config from disk in case recipes were edited externally.
			if freshCfg, _, _ := config.Load(a.opts.ConfigPath); len(freshCfg.Recipes) > 0 {
				a.cfg.Recipes = freshCfg.Recipes
				rec, ok = a.cfg.FindRecipe(name)
			}
		}
		if !ok {
			return control.Response{OK: false, Error: fmt.Sprintf("recipe %q not found", name)}
		}
		cwd := strings.TrimSpace(argString(args, "cwd"))
		if cwd == "" {
			cwd = strings.TrimSpace(argString(args, "folder"))
		}
		machine := strings.TrimSpace(argString(args, "machine"))
		if machine == "" {
			machine = strings.TrimSpace(argString(args, "on"))
		}
		here := argBool(args, "here", false)
		task := strings.TrimSpace(argString(args, "task"))
		if err := a.LaunchRecipeWithTask(ctx, rec, cwd, machine, task, here); err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		wsID, wsName := "", ""
		if ws := a.state.CurrentWorkspace(); ws != nil {
			wsID = ws.ID
			wsName = ws.Name
		}
		return control.Response{OK: true, Data: map[string]any{
			"action":    "run",
			"recipe":    rec.Name,
			"workspace": wsID,
			"name":      wsName,
			"tabs":      len(rec.Tabs),
			"here":      here,
		}}

	case "save", "capture":
		name := strings.TrimSpace(argString(args, "name"))
		if name == "" {
			return control.Response{OK: false, Error: "ui.recipe save requires --name"}
		}
		desc := strings.TrimSpace(argString(args, "desc"))
		if desc == "" {
			desc = strings.TrimSpace(argString(args, "description"))
		}
		rec, err := a.CaptureWorkspaceRecipe(name, desc)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		return control.Response{OK: true, Data: map[string]any{
			"action": "save",
			"saved":  true,
			"recipe": rec,
		}}

	default:
		return control.Response{OK: false, Error: fmt.Sprintf("invalid ui.recipe action %q (want list|run|save)", action)}
	}
}

func (a *App) ctrlSpaceNew(ctx context.Context, args map[string]any, hasCaller bool, callerPane *state.Pane) control.Response {
	machine := strings.TrimSpace(argString(args, "machine"))
	cwd := strings.TrimSpace(argString(args, "folder"))
	if cwd == "" && machine == "" {
		if hasCaller && callerPane != nil && callerPane.LastKnownCwd != "" {
			cwd = callerPane.LastKnownCwd
		} else {
			cwd = a.opts.InitialCwd
		}
	}
	if strings.HasPrefix(cwd, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			cwd = filepath.Join(home, cwd[2:])
		}
	}
	focus := argBool(args, "focus", true)
	argv, argvErr := buildControlArgv(args, machine)
	if argvErr != nil {
		return control.Response{OK: false, Error: argvErr.Error()}
	}

	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	spaceID := a.state.NewSharedSpaceID(machine)
	tabID := a.state.NewSharedTabID(machine)
	t, err := a.spawnTerminalFor(ctx, cwd, machine, spaceID, tabID, argv, "", cols, rows)
	if err != nil {
		return control.Response{OK: false, Error: "spawn workspace terminal failed: " + err.Error()}
	}
	name := strings.TrimSpace(argString(args, "name"))
	ws, tab, pane := a.state.AddWorkspaceWithFocus(name, cwd, machine, t.Address, focus)
	if ws != nil {
		ws.SourceSpaceID = spaceID
	}
	if tab != nil {
		tab.SourceTabID = tabID
		if tabName := strings.TrimSpace(argString(args, "tab")); tabName != "" {
			tab.Name = tabName
			tab.CustomName = true
		}
	}
	if focus {
		a.recomputeAndSync(ctx)
	}
	a.syncWhereLabels()
	return control.Response{
		OK: true,
		Data: map[string]any{
			"workspace": ws.ID,
			"name":      ws.Name,
			"tab":       tab.ID,
			"pane":      fmt.Sprintf("p%d", pane.ID),
			"terminal":  t.Address,
			"focused":   focus,
		},
	}
}

func (a *App) ctrlTabNew(ctx context.Context, args map[string]any, hasCaller bool, callerLoc state.PaneLocation, callerPane *state.Pane) control.Response {
	if len(a.state.Workspaces) == 0 {
		return a.ctrlSpaceNew(ctx, args, hasCaller, callerPane)
	}
	wsIdx := a.state.ActiveWorkspace
	if sp := argString(args, "space"); sp != "" {
		var err error
		wsIdx, err = a.state.ResolveWorkspaceIndexStrict(sp)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
	} else if hasCaller {
		wsIdx = callerLoc.WorkspaceIdx
	}
	ws := a.state.Workspaces[wsIdx]
	if ws.SourceSpaceID == "" {
		ws.SourceSpaceID = a.state.NewSharedSpaceID(ws.Machine)
	}
	cwd := strings.TrimSpace(argString(args, "folder"))
	if cwd == "" {
		cwd = ws.Cwd
	}
	if strings.HasPrefix(cwd, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			cwd = filepath.Join(home, cwd[2:])
		}
	}
	focus := argBool(args, "focus", true)
	tabName := strings.TrimSpace(argString(args, "name"))
	if rawWidget := strings.TrimSpace(argString(args, "widget")); rawWidget != "" {
		wk, ok := state.ParseWidgetKind(rawWidget)
		if !ok {
			return control.Response{OK: false, Error: fmt.Sprintf("invalid widget %q (want %s)", rawWidget, strings.Join(config.ValidWidgetKinds(), "|"))}
		}
		if len(argStringSlice(args, "argv")) > 0 || strings.TrimSpace(argString(args, "model")) != "" || strings.TrimSpace(argString(args, "task")) != "" || argBool(args, "wrap_agent", false) {
			return control.Response{OK: false, Error: "widget tabs cannot be combined with argv, model, task, or wrap_agent"}
		}
		tab, pane := a.state.AddWidgetTabWithFocus(wsIdx, tabName, wk, focus)
		if tab == nil || pane == nil {
			return control.Response{OK: false, Error: "failed to create widget tab"}
		}
		tab.SourceTabID = a.state.NewSharedTabID(ws.Machine)
		if cwd != "" && cwd != ws.Cwd {
			pane.LastKnownCwd = cwd
		}
		if focus {
			a.recomputeAndSync(ctx)
		}
		return control.Response{
			OK: true,
			Data: map[string]any{
				"workspace": ws.ID,
				"tab":       tab.ID,
				"pane":      fmt.Sprintf("p%d", pane.ID),
				"kind":      string(state.PaneWidget),
				"widget":    string(wk),
				"focused":   focus,
			},
		}
	}
	argv, argvErr := buildControlArgv(args, ws.Machine)
	if argvErr != nil {
		return control.Response{OK: false, Error: argvErr.Error()}
	}

	tabID := a.state.NewSharedTabID(ws.Machine)
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	t, err := a.spawnTerminalFor(ctx, cwd, ws.Machine, ws.SourceSpaceID, tabID, argv, "", cols, rows)
	if err != nil {
		return control.Response{OK: false, Error: "spawn tab terminal failed: " + err.Error()}
	}
	tab, pane := a.state.AddTabWithFocus(wsIdx, tabName, t.Address, focus)
	if tab != nil {
		tab.SourceTabID = tabID
	}
	if focus {
		a.recomputeAndSync(ctx)
	}
	a.syncWhereLabels()
	return control.Response{
		OK: true,
		Data: map[string]any{
			"workspace": ws.ID,
			"tab":       tab.ID,
			"pane":      fmt.Sprintf("p%d", pane.ID),
			"terminal":  t.Address,
			"focused":   focus,
		},
	}
}

func (a *App) ctrlPaneSplit(
	ctx context.Context,
	args map[string]any,
	resolvePane func() (state.PaneLocation, *state.Pane, error),
) control.Response {
	dirRaw := strings.ToLower(strings.TrimSpace(argString(args, "direction")))
	var dir layout.SplitDir
	switch dirRaw {
	case "", "vertical", "v", "right", "r":
		dir = layout.SplitVertical
	case "horizontal", "h", "down", "d":
		dir = layout.SplitHorizontal
	case "stack":
		dir = layout.SplitVertical
	default:
		return control.Response{OK: false, Error: fmt.Sprintf("invalid split direction %q (want vertical/right, horizontal/down, or stack)", dirRaw)}
	}
	loc, targetPane, err := resolvePane()
	if err != nil {
		return control.Response{OK: false, Error: err.Error()}
	}
	ws := a.state.Workspaces[loc.WorkspaceIdx]
	tab := ws.Tabs[loc.TabIdx]
	if ws.SourceSpaceID == "" {
		ws.SourceSpaceID = a.state.NewSharedSpaceID(ws.Machine)
	}
	if tab.SourceTabID == "" {
		tab.SourceTabID = a.state.NewSharedTabID(ws.Machine)
	}
	cwd := strings.TrimSpace(argString(args, "folder"))
	if cwd == "" {
		cwd = ws.Cwd
		if targetPane != nil && targetPane.LastKnownCwd != "" {
			cwd = targetPane.LastKnownCwd
		}
	}
	if strings.HasPrefix(cwd, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			cwd = filepath.Join(home, cwd[2:])
		}
	}

	cols, rows := 80, 24
	w, h := a.screen.Size()
	dw, dh := a.defaultPaneSize(w, h)
	if dir == layout.SplitVertical {
		cols = maxInt(10, dw/2)
		rows = maxInt(4, dh)
	} else {
		cols = maxInt(10, dw)
		rows = maxInt(4, dh/2)
	}
	focus := argBool(args, "focus", true)
	isStack := argBool(args, "stack", false) || dirRaw == "stack"
	if isStack {
		cols = maxInt(10, dw)
		rows = maxInt(4, dh)
	}
	if rawWidget := strings.TrimSpace(argString(args, "widget")); rawWidget != "" {
		wk, ok := state.ParseWidgetKind(rawWidget)
		if !ok {
			return control.Response{OK: false, Error: fmt.Sprintf("invalid widget %q (want %s)", rawWidget, strings.Join(config.ValidWidgetKinds(), "|"))}
		}
		if len(argStringSlice(args, "argv")) > 0 || strings.TrimSpace(argString(args, "model")) != "" || strings.TrimSpace(argString(args, "task")) != "" || argBool(args, "wrap_agent", false) {
			return control.Response{OK: false, Error: "widget splits cannot be combined with argv, model, task, or wrap_agent"}
		}
		var newPane *state.Pane
		if isStack {
			newPane = a.state.StackNewWidgetWithFocus(loc.WorkspaceIdx, loc.TabIdx, targetPane.ID, wk, focus)
		} else {
			newPane = a.state.SplitWidgetPaneWithFocus(loc.WorkspaceIdx, loc.TabIdx, targetPane.ID, dir, wk, focus)
		}
		if newPane == nil {
			return control.Response{OK: false, Error: "failed to split widget pane"}
		}
		if cwd != "" {
			newPane.LastKnownCwd = cwd
		}
		if focus || (loc.WorkspaceIdx == a.state.ActiveWorkspace && loc.TabIdx == ws.ActiveTab) {
			a.recomputeAndSync(ctx)
		}
		outDir := string(dir)
		if isStack {
			outDir = "stack"
		}
		return control.Response{
			OK: true,
			Data: map[string]any{
				"workspace": ws.ID,
				"tab":       tab.ID,
				"pane":      fmt.Sprintf("p%d", newPane.ID),
				"kind":      string(state.PaneWidget),
				"widget":    string(wk),
				"direction": outDir,
				"stack":     isStack,
				"focused":   focus,
			},
		}
	}
	argv, argvErr := buildControlArgv(args, ws.Machine)
	if argvErr != nil {
		return control.Response{OK: false, Error: argvErr.Error()}
	}

	t, err := a.spawnTerminalFor(ctx, cwd, ws.Machine, ws.SourceSpaceID, tab.SourceTabID, argv, "", cols, rows)
	if err != nil {
		return control.Response{OK: false, Error: "spawn split terminal failed: " + err.Error()}
	}
	var newPane *state.Pane
	if isStack {
		newPane = a.state.StackNewPaneWithFocus(loc.WorkspaceIdx, loc.TabIdx, targetPane.ID, t.Address, focus)
	} else {
		newPane = a.state.SplitPaneWithFocus(loc.WorkspaceIdx, loc.TabIdx, targetPane.ID, dir, t.Address, focus)
	}
	if newPane == nil {
		return control.Response{OK: false, Error: "failed to split pane"}
	}
	// If the split happened inside the currently visible tab (or focus moved there), attach immediately.
	if focus || (loc.WorkspaceIdx == a.state.ActiveWorkspace && loc.TabIdx == ws.ActiveTab) {
		a.recomputeAndSync(ctx)
	}
	a.syncWhereLabels()
	outDir := string(dir)
	if isStack {
		outDir = "stack"
	}
	return control.Response{
		OK: true,
		Data: map[string]any{
			"workspace": ws.ID,
			"tab":       tab.ID,
			"pane":      fmt.Sprintf("p%d", newPane.ID),
			"terminal":  t.Address,
			"direction": outDir,
			"stack":     isStack,
			"focused":   focus,
		},
	}
}

func (a *App) ctrlPaneStack(
	ctx context.Context,
	args map[string]any,
	resolvePane func() (state.PaneLocation, *state.Pane, error),
) control.Response {
	loc, incomingPane, err := resolvePane()
	if err != nil {
		return control.Response{OK: false, Error: err.Error()}
	}
	ws := a.state.Workspaces[loc.WorkspaceIdx]
	tab := ws.Tabs[loc.TabIdx]
	if tab == nil || tab.Layout == nil {
		return control.Response{OK: false, Error: "no active tab layout"}
	}
	var targetID layout.PaneID
	if tgtRaw := strings.TrimSpace(argString(args, "target")); tgtRaw != "" {
		tLoc, tPane, ok := a.state.ResolvePaneTarget(tgtRaw)
		if !ok || tPane == nil {
			return control.Response{OK: false, Error: fmt.Sprintf("target pane %q not found", tgtRaw)}
		}
		if tLoc.WorkspaceIdx != loc.WorkspaceIdx || tLoc.TabIdx != loc.TabIdx {
			return control.Response{OK: false, Error: "target pane must be in the same tab (use pane.join first)"}
		}
		targetID = tPane.ID
	} else {
		for _, dir := range []layout.NavDir{layout.NavLeft, layout.NavRight, layout.NavUp, layout.NavDown} {
			if nb, ok := layout.FindNeighborInRects(a.geom.Panes, incomingPane.ID, dir); ok && !state.IsDockPaneID(nb) && tab.Layout.Contains(nb) {
				targetID = nb
				break
			}
		}
		if targetID == 0 {
			for _, pid := range tab.Layout.PaneIDs() {
				if pid != incomingPane.ID {
					targetID = pid
					break
				}
			}
		}
	}
	defaultFocus := tab.Layout.Focus == incomingPane.ID
	focus := argBool(args, "focus", defaultFocus)
	if targetID == 0 || !a.state.StackPaneOntoWithFocus(tab, targetID, incomingPane.ID, focus) {
		return control.Response{OK: false, Error: "cannot stack pane onto target"}
	}
	a.recomputeAndSync(ctx)
	peers, active := tab.Layout.StackPeers(incomingPane.ID)
	return control.Response{
		OK: true,
		Data: map[string]any{
			"workspace": ws.ID,
			"tab":       tab.ID,
			"pane":      fmt.Sprintf("p%d", incomingPane.ID),
			"target":    fmt.Sprintf("p%d", targetID),
			"stack_len": len(peers),
			"active":    active,
			"focused":   tab.Layout.Focus == incomingPane.ID,
		},
	}
}

func (a *App) ctrlPaneUnstack(
	ctx context.Context,
	args map[string]any,
	resolvePane func() (state.PaneLocation, *state.Pane, error),
) control.Response {
	loc, pane, err := resolvePane()
	if err != nil {
		return control.Response{OK: false, Error: err.Error()}
	}
	dir := layout.SplitVertical
	switch strings.ToLower(strings.TrimSpace(argString(args, "direction"))) {
	case "", "v", "vert", "vertical", "right":
		dir = layout.SplitVertical
	case "h", "horiz", "horizontal", "down":
		dir = layout.SplitHorizontal
	default:
		return control.Response{OK: false, Error: "invalid direction (want vertical|horizontal)"}
	}
	ws := a.state.Workspaces[loc.WorkspaceIdx]
	tab := ws.Tabs[loc.TabIdx]
	defaultFocus := tab != nil && tab.Layout != nil && tab.Layout.Focus == pane.ID
	focus := argBool(args, "focus", defaultFocus)
	if !a.state.UnstackPaneWithFocus(tab, pane.ID, dir, focus) {
		return control.Response{OK: false, Error: "pane is not inside a multi-pane stack"}
	}
	a.recomputeAndSync(ctx)
	return control.Response{
		OK: true,
		Data: map[string]any{
			"workspace": ws.ID,
			"tab":       tab.ID,
			"pane":      fmt.Sprintf("p%d", pane.ID),
			"direction": string(dir),
			"focused":   tab.Layout.Focus == pane.ID,
		},
	}
}

func (a *App) ctrlFocus(ctx context.Context, args map[string]any) control.Response {
	target := strings.TrimSpace(argString(args, "target"))
	if target == "" {
		target = strings.TrimSpace(argString(args, "terminal"))
	}
	if target == "" {
		target = strings.TrimSpace(argString(args, "pane"))
	}
	if target == "" {
		return control.Response{OK: false, Error: "focus requires a target (--target, --terminal, or --pane)"}
	}

	switch strings.ToLower(target) {
	case "next":
		if !a.state.CycleAgent(+1) {
			return control.Response{OK: false, Error: "no agents to focus"}
		}
		a.clearPanelZoom()
		a.returnFocusToTerminal()
		a.recomputeAndSync(ctx)
		a.syncWhereLabels()
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}
	case "prev":
		if !a.state.CycleAgent(-1) {
			return control.Response{OK: false, Error: "no agents to focus"}
		}
		a.clearPanelZoom()
		a.returnFocusToTerminal()
		a.recomputeAndSync(ctx)
		a.syncWhereLabels()
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}
	case "alert", "notification":
		if !a.state.OpenLatestNotification() {
			return control.Response{OK: false, Error: "no pending notifications"}
		}
		a.clearPanelZoom()
		a.returnFocusToTerminal()
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}
	}

	if strings.HasPrefix(strings.ToLower(target), "ws:") {
		q := strings.TrimSpace(target[3:])
		idx, err := a.state.ResolveWorkspaceIndexStrict(q)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		a.state.SwitchWorkspace(idx)
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}
	}
	if strings.HasPrefix(strings.ToLower(target), "tab:") {
		q := strings.TrimSpace(target[4:])
		idx, err := a.state.ResolveTabIndexStrict(a.state.ActiveWorkspace, q)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}
		}
		a.state.SwitchTab(idx)
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}
	}

	// 1. Mounted pane by terminal addr, terminal name, pane ID, or custom pane name.
	if loc, _, ok := a.state.ResolvePaneTarget(target); ok {
		a.state.FocusLocation(loc)
		a.clearPanelZoom()
		a.returnFocusToTerminal()
		a.recomputeAndSync(ctx)
		return control.Response{OK: true, Data: a.buildStatusSnapshot()}
	}

	// 2. Live unmounted sub-agent -> mount in vertical split beside nearest mounted parent.
	if addr, ok := a.state.ResolveTerminalAddress(target); ok {
		if t := a.state.Terminals[addr]; t != nil && t.IsLive() {
			if t.Parent != nil && *t.Parent != "" {
				if _, mounted := a.state.MountSubAgent(*t.Parent, addr); mounted {
					a.clearDetachedFlag(addr)
					a.recomputeAndSync(ctx)
					a.syncWhereLabels()
					return control.Response{OK: true, Data: a.buildStatusSnapshot()}
				}
			}
			// Unmounted standalone live terminal -> adopt into a new tab in current workspace and focus.
			a.clearDetachedFlag(addr)
			if len(a.state.Workspaces) == 0 {
				ws, tab, _ := a.state.AddWorkspace("adopted", a.opts.InitialCwd, "", addr)
				if ws != nil && tab != nil {
					a.syncPaneHierarchyLabels(addr, ws, tab)
				}
			} else {
				ws := a.state.CurrentWorkspace()
				tab, _ := a.state.AddTab(a.state.ActiveWorkspace, "", addr)
				if ws != nil && tab != nil {
					a.syncPaneHierarchyLabels(addr, ws, tab)
				}
			}
			a.recomputeAndSync(ctx)
			a.syncWhereLabels()
			return control.Response{OK: true, Data: a.buildStatusSnapshot()}
		}
	}

	return control.Response{OK: false, Error: fmt.Sprintf("target %q not found", target)}
}

func (a *App) resolveTabTarget(args map[string]any, hasCaller bool, callerLoc state.PaneLocation) (int, int, error) {
	wsIdx := a.state.ActiveWorkspace
	if sp := argString(args, "space"); sp != "" {
		var err error
		wsIdx, err = a.state.ResolveWorkspaceIndexStrict(sp)
		if err != nil {
			return -1, -1, err
		}
	} else if hasCaller {
		wsIdx = callerLoc.WorkspaceIdx
	}
	if wsIdx < 0 || wsIdx >= len(a.state.Workspaces) {
		return -1, -1, errors.New("no active workspace")
	}
	ws := a.state.Workspaces[wsIdx]
	if q := argString(args, "id"); q != "" {
		ti, err := a.state.ResolveTabIndexStrict(wsIdx, q)
		if err != nil {
			return -1, -1, err
		}
		return wsIdx, ti, nil
	}
	if hasCaller && wsIdx == callerLoc.WorkspaceIdx && callerLoc.TabIdx < len(ws.Tabs) {
		return wsIdx, callerLoc.TabIdx, nil
	}
	if ws.ActiveTab < 0 || ws.ActiveTab >= len(ws.Tabs) {
		return -1, -1, errors.New("no active tab")
	}
	return wsIdx, ws.ActiveTab, nil
}

func (a *App) resolveTerminalTarget(args map[string]any, hasCaller bool, callerPane *state.Pane) (string, error) {
	if raw := argString(args, "terminal"); raw != "" {
		if addr, ok := a.state.ResolveTerminalAddress(raw); ok {
			return addr, nil
		}
		if _, p, ok := a.state.ResolvePaneTarget(raw); ok && p != nil {
			if p.IsWidget() {
				return "", fmt.Errorf("pane p%d is a %s widget (not a terminal)", p.ID, p.Widget)
			}
			return p.TerminalAddr, nil
		}
		return "", fmt.Errorf("terminal %q not found", raw)
	}
	if hasCaller && callerPane != nil && callerPane.TerminalAddr != "" {
		return callerPane.TerminalAddr, nil
	}
	_, _, pane := a.state.FocusedPane()
	if pane == nil || pane.TerminalAddr == "" {
		return "", errors.New("no focused terminal")
	}
	return pane.TerminalAddr, nil
}

func (a *App) setTerminalPinned(addr string, pinned bool) error {
	t := a.state.Terminals[addr]
	if t == nil {
		return fmt.Errorf("terminal %q not found", addr)
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		return errors.New("not connected to herdr-core")
	}
	val := ""
	if t.Labels == nil {
		t.Labels = make(map[string]string)
	}
	if pinned {
		val = "1"
		t.Labels["herdr.pinned"] = "1"
	} else {
		delete(t.Labels, "herdr.pinned")
	}
	lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
	defer cancel()
	return c.LabelTerminal(lctx, addr, map[string]string{"herdr.pinned": val})
}

func (a *App) closePaneByLocationWithKill(ctx context.Context, loc state.PaneLocation, paneID layout.PaneID, killTerminal bool) {
	if loc.WorkspaceIdx < 0 || loc.WorkspaceIdx >= len(a.state.Workspaces) {
		return
	}
	ws := a.state.Workspaces[loc.WorkspaceIdx]
	if loc.TabIdx < 0 || loc.TabIdx >= len(ws.Tabs) {
		return
	}
	tab := ws.Tabs[loc.TabIdx]
	var addr string
	if p := tab.Panes[paneID]; p != nil {
		addr = p.TerminalAddr
	}
	a.closePaneByLocation(ctx, loc, paneID)
	if killTerminal && addr != "" {
		a.closingAddrs[addr] = true
		if c := a.currentClient(); c != nil {
			go func() {
				kctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
				_ = c.KillTerminal(kctx, addr)
				cancel()
			}()
		}
	} else if !killTerminal && addr != "" {
		a.clearWhereLabels([]string{addr})
	}
	a.syncWhereLabels()
}

func buildControlArgv(args map[string]any, machine string) ([]string, error) {
	argv := argStringSlice(args, "argv")
	model := strings.TrimSpace(argString(args, "model"))
	task := strings.TrimSpace(argString(args, "task"))
	wrap := argBool(args, "wrap_agent", false)
	if len(argv) == 0 {
		if model != "" {
			return nil, fmt.Errorf("--model %q requires an agent command", model)
		}
		return nil, nil
	}
	if model != "" && !programs.SupportsModelFlag(argv) {
		return nil, fmt.Errorf("%s has no known --model flag", argv[0])
	}
	if wrap {
		return programs.WrapAgentArgvWithOptions(argv, model, nil, task, machine), nil
	}
	if model != "" || task != "" {
		return programs.ApplyAgentOptions(argv, model, nil, task), nil
	}
	return argv, nil
}

func parseNavDir(raw string) (layout.NavDir, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "left", "l":
		return layout.NavLeft, nil
	case "down", "d":
		return layout.NavDown, nil
	case "up", "u":
		return layout.NavUp, nil
	case "right", "r":
		return layout.NavRight, nil
	default:
		return 0, fmt.Errorf("invalid direction %q (want left|right|up|down)", raw)
	}
}

func argString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case bool:
		return strconv.FormatBool(x)
	default:
		return fmt.Sprintf("%v", x)
	}
}

func argBool(args map[string]any, key string, def bool) bool {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(x))
		if err == nil {
			return b
		}
	}
	return def
}

func argInt(args map[string]any, key string) (int, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		return n, err == nil
	}
	return 0, false
}

func argStringSlice(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	switch x := v.(type) {
	case []string:
		return append([]string(nil), x...)
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			} else if item != nil {
				out = append(out, fmt.Sprintf("%v", item))
			}
		}
		return out
	case string:
		if strings.TrimSpace(x) == "" {
			return nil
		}
		return []string{x}
	}
	return nil
}
