package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

// selectedHerdAgent returns the currently highlighted HERD agent entry (false if on a group header or out of bounds).
func (a *App) selectedHerdAgent() (state.AgentEntry, bool) {
	rows := a.geom.SidebarLowerRows
	if len(rows) == 0 {
		rows, _ = a.state.SidebarLowerRows()
	}
	if a.state.SelectedAgentRow < 0 || a.state.SelectedAgentRow >= len(rows) {
		return state.AgentEntry{}, false
	}
	row := rows[a.state.SelectedAgentRow]
	if row.Kind != state.SidebarRowEntry {
		return state.AgentEntry{}, false
	}
	return row.Entry, true
}

// quickApproveOrDeny sends 'y'+Enter or 'n'+Enter to a blocked agent via hc terminal.keys
// without switching away from the active workspace/pane.
func (a *App) quickApproveOrDeny(ctx context.Context, addr, displayName, status string, approve bool) {
	if addr == "" {
		return
	}
	if w, _, _, _ := a.state.TerminalStatus(addr); w != "" {
		status = w
	}
	if status != "blocked" {
		a.state.SetToast("Agent is not blocked — press r to send a reply", false, 2200*time.Millisecond)
		return
	}
	key := "n"
	label := "No"
	if approve {
		key = "y"
		label = "Yes"
	}
	a.quickSendKeys(ctx, addr, displayName, []string{key, "enter"}, label)
}

func (a *App) quickSendKeys(ctx context.Context, addr, displayName string, keys []string, label string) {
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		a.state.SetToast("Not connected to herdr-core", true, 2500*time.Millisecond)
		return
	}
	if displayName == "" {
		displayName = addr
	}
	a.state.MarkTerminalNotificationsRead(addr)
	if _, pane, ok := a.state.FindPaneByTerminal(addr); ok && pane != nil && pane.SeenSeq < pane.LastStatusChangeSeq {
		pane.SeenSeq = pane.LastStatusChangeSeq
	}
	go func() {
		sctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		err := c.SendKeys(sctx, addr, keys)
		a.post(func() {
			if err != nil {
				a.reportRuntimeError("hc", "Send failed: "+err.Error(), err, 3*time.Second)
			} else {
				a.state.SetToast(fmt.Sprintf("Sent %s to %s", label, displayName), false, 2*time.Second)
			}
			a.markDirty()
		})
	}()
}

// openQuickReplyModal opens a reply input box targeted at addr without switching panes.
func (a *App) openQuickReplyModal(addr, displayName, statusMsg string) {
	if addr == "" {
		return
	}
	if displayName == "" {
		displayName = addr
	}
	prompt := fmt.Sprintf("Send line + Enter to %s (%s):", displayName, addr)
	if strings.TrimSpace(statusMsg) != "" {
		prompt = statusMsg
	}
	prefill := ""
	if failed := strings.TrimSpace(a.failedFirstTasks[addr]); failed != "" {
		prefill = failed
		if t := a.state.Terminals[addr]; t != nil && t.FirstMessage != nil && !t.FirstMessage.Sent && t.FirstMessage.Reason != nil && strings.TrimSpace(*t.FirstMessage.Reason) != "" {
			prompt = fmt.Sprintf("Initial task not sent (%s) — Enter to resend:", strings.TrimSpace(*t.FirstMessage.Reason))
		} else {
			prompt = "Initial task was not sent — Enter to resend:"
		}
	}
	a.state.Modal = &state.ModalState{
		Kind:        state.ModalInput,
		Title:       "Quick Reply · " + displayName,
		Prompt:      prompt,
		Query:       prefill,
		InputAction: state.InputSendToTerminal,
		TargetAddr:  addr,
		Extra:       displayName,
	}
}

// sendQuickReply delivers text + Enter via hc terminal.send (Force: true so blocked agents accept the reply)
// without switching away from the active workspace/pane.
func (a *App) sendQuickReply(_ context.Context, addr, displayName, text string) {
	if addr == "" || strings.TrimSpace(text) == "" {
		return
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		a.state.SetToast("Not connected to herdr-core", true, 2500*time.Millisecond)
		return
	}
	if displayName == "" {
		displayName = addr
	}
	a.state.MarkTerminalNotificationsRead(addr)
	if _, pane, ok := a.state.FindPaneByTerminal(addr); ok && pane != nil && pane.SeenSeq < pane.LastStatusChangeSeq {
		pane.SeenSeq = pane.LastStatusChangeSeq
	}
	a.state.SetToast("Delivering reply to "+displayName+"…", false, 3*time.Second)
	parentCtx := a.bgCtx()
	go func() {
		// Allow enough room for hc's ~3s quiet pause plus up to 60s draft_wait.
		sctx, cancel := context.WithTimeout(parentCtx, 75*time.Second)
		defer cancel()
		res, err := c.SendTerminalResult(sctx, addr, text, true)
		a.post(func() {
			if err != nil {
				a.reportRuntimeError("hc", "Reply failed: "+err.Error(), err, 3500*time.Millisecond)
			} else {
				delete(a.failedFirstTasks, addr)
				if res.Started != nil && !*res.Started {
					a.state.SetToast(fmt.Sprintf("Sent to %s (turn %d), but agent did not start working", displayName, res.Turn), true, 4*time.Second)
				} else {
					a.state.SetToast("Replied to "+displayName, false, 2*time.Second)
				}
			}
			a.markDirty()
		})
	}()
}

func formatInterruptKey(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "esc", "escape":
		return "Esc"
	case "ctrl+c", "ctrl-c":
		return "Ctrl+C"
	case "":
		return "interrupt"
	default:
		return raw
	}
}

func formatInterruptToast(displayName string, res hc.InterruptResult) (string, bool) {
	key := formatInterruptKey(res.Key)
	switch strings.ToLower(strings.TrimSpace(res.Outcome)) {
	case "stopped":
		return fmt.Sprintf("Sent %s — %s stopped", key, displayName), false
	case "exited":
		return fmt.Sprintf("Sent %s — %s exited", key, displayName), false
	case "still_working":
		return fmt.Sprintf("Sent %s to %s (still working)", key, displayName), true
	default:
		return fmt.Sprintf("Sent %s to %s", key, displayName), false
	}
}

// quickInterruptAgent sends terminal.interrupt to addr without switching panes
// and displays the actual key (Esc or Ctrl+C) and outcome returned by herdr-core.
func (a *App) quickInterruptAgent(_ context.Context, addr, displayName string) {
	if addr == "" {
		return
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		a.state.SetToast("Not connected to herdr-core", true, 2500*time.Millisecond)
		return
	}
	if displayName == "" {
		displayName = addr
	}
	a.state.SetToast("Interrupting "+displayName+"…", false, 2*time.Second)
	parentCtx := a.bgCtx()
	go func() {
		// Default hc interrupt watch window is 10s.
		sctx, cancel := context.WithTimeout(parentCtx, 12*time.Second)
		defer cancel()
		res, err := c.InterruptTerminalResult(sctx, addr, nil)
		a.post(func() {
			if err != nil {
				a.reportRuntimeError("hc", "Interrupt failed: "+err.Error(), err, 3*time.Second)
			} else {
				msg, isErr := formatInterruptToast(displayName, res)
				a.state.SetToast(msg, isErr, 2500*time.Millisecond)
			}
			a.markDirty()
		})
	}()
}

// toggleTabBroadcast toggles per-tab Broadcast / Sync Panes (`prefix+b`) with safety guardrails.
func (a *App) toggleTabBroadcast(ctx context.Context) {
	tab := a.state.CurrentTab()
	if tab == nil || tab.Layout == nil {
		return
	}
	if tab.Broadcast {
		tab.Broadcast = false
		a.state.StateDirty = true
		a.recomputeAndSync(ctx)
		a.state.SetToast("Broadcast OFF", false, 1800*time.Millisecond)
		return
	}
	paneCount := tab.Layout.PaneCount()
	if paneCount <= 1 {
		a.state.SetToast("Split panes first to sync input across panes", true, 2200*time.Millisecond)
		return
	}
	if tab.Zoomed || a.geom.IsMobile {
		a.state.SetToast("Unzoom tab first — broadcast only sends to visible panes", true, 2400*time.Millisecond)
		return
	}
	tab.Broadcast = true
	a.state.StateDirty = true
	a.recomputeAndSync(ctx)
	a.state.SetToast(fmt.Sprintf("Broadcast ON — syncing %d panes", paneCount), false, 2200*time.Millisecond)
}

// clearNotificationsAndSyncSeen clears notification history and marks any unread terminals referenced
// by those alerts as read (`herdr.seen = turn`) so HERD stays in sync.
func (a *App) clearNotificationsAndSyncSeen() {
	addrs := make(map[string]bool)
	for _, n := range a.state.Notifications {
		if n.Target.TerminalAddr != "" {
			addrs[n.Target.TerminalAddr] = true
		}
	}
	a.state.ClearNotifications()
	for addr := range addrs {
		if a.isTerminalCurrentlyUnread(addr) {
			_, _, _ = a.applyTerminalReadUnread(addr, "read", false)
		}
	}
}

func buildRichNotification(st *state.AppState, loc state.PaneLocation, status, statusKind, msg, summary string) state.Notification {
	n := state.Notification{
		Target:     loc,
		Status:     status,
		StatusKind: statusKind,
		Message:    msg,
		Summary:    summary,
		CreatedAt:  time.Now(),
	}
	if t := st.Terminals[loc.TerminalAddr]; t != nil {
		n.TerminalName = t.DisplayName()
		if p := programs.Resolve(t); p.Name != "" {
			n.Program = p
			n.HasProgram = true
		}
	}
	if loc.WorkspaceIdx >= 0 && loc.WorkspaceIdx < len(st.Workspaces) {
		n.WorkspaceName = st.Workspaces[loc.WorkspaceIdx].Name
	}
	return n
}

func (a *App) hasOutputWatch(addr string) (string, bool) {
	if addr == "" || a.outputWatches == nil {
		return "", false
	}
	w, ok := a.outputWatches[addr]
	return w.pattern, ok
}

func (a *App) cancelOutputWatch(addr string) bool {
	if addr == "" || a.outputWatches == nil {
		return false
	}
	w, ok := a.outputWatches[addr]
	if !ok {
		return false
	}
	delete(a.outputWatches, addr)
	if w.cancel != nil {
		w.cancel()
	}
	return true
}

func (a *App) openWatchOutputModal() {
	_, _, pane := a.state.FocusedPane()
	if pane == nil || pane.TerminalAddr == "" {
		a.state.SetToast("No focused terminal to watch", true, 2200*time.Millisecond)
		return
	}
	addr := pane.TerminalAddr
	name := addr
	if t := a.state.Terminals[addr]; t != nil {
		name = t.DisplayName()
	}
	existing, _ := a.hasOutputWatch(addr)
	a.state.Modal = &state.ModalState{
		Kind:        state.ModalInput,
		Title:       "Watch Output · " + name,
		Prompt:      "Notify when pane output contains (plain text):",
		Query:       existing,
		InputAction: state.InputWatchOutput,
		TargetAddr:  addr,
		Extra:       name,
	}
}

// startOutputWatch attaches a one-shot `terminal.wait --output` watcher for plain
// (non-OSC 7501) panes such as builds or dev servers, triggering a toast, notification
// entry, and host notification when the text appears (or the process exits).
func (a *App) startOutputWatch(addr, displayName, pattern string) {
	pattern = strings.TrimSpace(pattern)
	if addr == "" || pattern == "" {
		return
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		a.state.SetToast("Not connected to herdr-core", true, 2500*time.Millisecond)
		return
	}
	if displayName == "" {
		displayName = addr
	}
	a.cancelOutputWatch(addr)
	if a.outputWatches == nil {
		a.outputWatches = make(map[string]outputWatchEntry)
	}
	a.outputWatchSeq++
	watchID := a.outputWatchSeq
	wctx, cancel := context.WithCancel(a.bgCtx())
	a.outputWatches[addr] = outputWatchEntry{
		id:      watchID,
		pattern: pattern,
		cancel:  cancel,
	}
	a.state.SetToast(fmt.Sprintf("Watching %s for %q", displayName, pattern), false, 2500*time.Millisecond)

	go func() {
		defer cancel()
		waitSec := 180.0
		for {
			res, err := c.WaitTerminal(wctx, hc.WaitParams{
				Terminal: addr,
				Output:   pattern,
				Timeout:  &waitSec,
			})
			if wctx.Err() != nil {
				return
			}
			if err != nil {
				a.post(func() {
					if cur, ok := a.outputWatches[addr]; ok && cur.id == watchID {
						delete(a.outputWatches, addr)
					}
					a.reportRuntimeError("watch", "Output watch failed: "+err.Error(), err, 3500*time.Millisecond)
					a.markDirty()
				})
				return
			}
			if !res.Ended && strings.EqualFold(res.Reason, "timeout") {
				continue
			}
			a.post(func() {
				if cur, ok := a.outputWatches[addr]; ok && cur.id == watchID {
					delete(a.outputWatches, addr)
				}
				status := "done"
				title := displayName + " watch ended"
				body := fmt.Sprintf("Stopped while watching for %q", pattern)
				isErr := false
				reason := strings.ToLower(strings.TrimSpace(res.Reason))
				switch reason {
				case "output":
					status = "done"
					title = displayName + " output matched"
					body = fmt.Sprintf("Output matched %q", pattern)
				case "exit":
					status = "error"
					title = displayName + " exited"
					body = fmt.Sprintf("Exited before matching %q", pattern)
					isErr = true
				case "status":
					stWord := "stopped"
					if res.Status != nil && strings.TrimSpace(*res.Status) != "" {
						stWord = strings.TrimSpace(*res.Status)
					}
					status = stWord
					title = fmt.Sprintf("%s (%s)", displayName, stWord)
					body = fmt.Sprintf("Status %s while watching %q", stWord, pattern)
					isErr = status == "error" || status == "blocked"
				default:
					if reason != "" {
						title = fmt.Sprintf("%s watch ended (%s)", displayName, reason)
					}
				}
				if loc, _, ok := a.state.FindPaneByTerminal(addr); ok {
					a.state.PushNotification(loc, status, body)
				}
				a.emitHostAlert(addr, title, body)
				a.state.SetToast(title+": "+body, isErr, 4500*time.Millisecond)
				a.markDirty()
			})
			return
		}
	}()
}

func (a *App) openCoreHealthModal() {
	m := &state.ModalState{
		Kind:              state.ModalCoreHealth,
		Title:             "herdr-core Health",
		CoreStatusLoading: true,
	}
	a.state.Modal = m
	a.refreshCoreHealth(m)
}

func (a *App) refreshCoreHealth(m *state.ModalState) {
	if m == nil {
		return
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		m.CoreStatusLoading = false
		m.CoreStatusErr = "not connected to herdr-core"
		return
	}
	m.CoreStatusLoading = true
	m.CoreStatusErr = ""
	parentCtx := a.bgCtx()
	go func() {
		sctx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
		defer cancel()
		st, err := c.ServerStatus(sctx)
		a.post(func() {
			if a.state.Modal != m {
				return
			}
			m.CoreStatusLoading = false
			if err != nil {
				m.CoreStatusErr = err.Error()
			} else {
				cp := st
				m.CoreStatus = &cp
				m.CoreStatusErr = ""
			}
			a.markDirty()
		})
	}()
}

func posixQuoteArg(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func (a *App) copyCoreLingerCmd(m *state.ModalState) {
	if m == nil || m.CoreStatus == nil || m.CoreStatus.KeepsRunningAfterLogout == nil || *m.CoreStatus.KeepsRunningAfterLogout {
		return
	}
	userArg := "<user>"
	if m.CoreStatus.LogoutLingerUser != nil && strings.TrimSpace(*m.CoreStatus.LogoutLingerUser) != "" {
		userArg = posixQuoteArg(strings.TrimSpace(*m.CoreStatus.LogoutLingerUser))
	}
	cmd := "sudo loginctl enable-linger -- " + userArg
	go func(payload string) {
		err := ui.CopyToClipboard(payload)
		a.post(func() {
			if err != nil {
				a.reportRuntimeError("clipboard", "Copy failed: "+err.Error(), err, 3*time.Second)
			} else {
				a.state.SetToast("Copied: "+payload, false, 2500*time.Millisecond)
			}
			a.markDirty()
		})
	}(cmd)
}

func (a *App) handleCoreHealthModalKey(m *state.ModalState, ev *tcell.EventKey) {
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			a.state.Modal = nil
		case 'r':
			a.refreshCoreHealth(m)
		case 'c':
			a.copyCoreLingerCmd(m)
		}
	}
}
