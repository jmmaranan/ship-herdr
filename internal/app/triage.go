package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v2"

	"github.com/herdrdev/ship-herdr/internal/programs"
	"github.com/herdrdev/ship-herdr/internal/state"
)

const (
	peekMaxLines      = 6
	peekMinRefreshGap = 400 * time.Millisecond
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

// currentPeekTargetAddr returns the terminal address currently displayed in either
// the focused HERD Peek card or the open Alert Inbox modal, if any.
func (a *App) currentPeekTargetAddr() string {
	if m := a.state.Modal; m != nil && m.Kind == state.ModalNotifications {
		items := a.state.FilteredNotifications(m.NotifFilter, m.Query)
		if len(items) > 0 {
			idx := m.Selected
			if idx < 0 {
				idx = 0
			}
			if idx >= len(items) {
				idx = len(items) - 1
			}
			return items[idx].Target.TerminalAddr
		}
		return ""
	}
	if a.state.Mode == state.ModeNavigate && a.state.NavigateSection == 1 && a.state.SidebarPeekEnabled {
		if e, ok := a.selectedHerdAgent(); ok {
			return e.TerminalAddr
		}
	}
	return ""
}

// refreshSelectedHerdPeek populates or refreshes the Agent Peek preview for the highlighted HERD agent.
func (a *App) refreshSelectedHerdPeek(ctx context.Context, forceRPC bool) {
	if !a.state.SidebarPeekEnabled {
		return
	}
	if e, ok := a.selectedHerdAgent(); ok && e.TerminalAddr != "" {
		a.refreshPeekForAddr(ctx, e.TerminalAddr, forceRPC)
	}
}

// parsePeekOutput strips ANSI escapes from hc terminal.read output and returns the last maxLines non-empty lines.
func parsePeekOutput(raw string, maxLines int) []string {
	if maxLines <= 0 || raw == "" {
		return nil
	}
	clean := ansi.Strip(raw)
	clean = strings.ReplaceAll(clean, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	parts := strings.Split(clean, "\n")
	rev := make([]string, 0, maxLines)
	for i := len(parts) - 1; i >= 0 && len(rev) < maxLines; i-- {
		line := strings.TrimSpace(parts[i])
		if line == "" {
			continue
		}
		rev = append(rev, line)
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// refreshPeekForAddr updates AppState.PeekCache[addr] using zero-latency local PaneVT when mounted,
// falling back to an async bounded hc terminal.read RPC for background/unmounted/SSH terminals.
func (a *App) refreshPeekForAddr(ctx context.Context, addr string, forceRPC bool) {
	if addr == "" {
		return
	}
	if a.state.PeekCache == nil {
		a.state.PeekCache = make(map[string]*state.PeekSnapshot)
	}
	// 1. Fast path: locally attached PaneVT has live screen + scrollback in memory.
	if _, pane, ok := a.state.FindPaneByTerminal(addr); ok && pane != nil {
		if pvt := a.PaneVT(pane.ID); pvt != nil {
			if lines := pvt.TailLines(peekMaxLines); len(lines) > 0 {
				a.state.PeekCache[addr] = &state.PeekSnapshot{
					Addr:      addr,
					Lines:     lines,
					FetchedAt: time.Now(),
				}
				if !forceRPC {
					return
				}
			}
		}
	}

	// 2. Async hc terminal.read fallback (covers background/unmounted/remote SSH terminals).
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		return
	}
	if a.peekInFlight[addr] {
		return
	}
	existing := a.state.PeekCache[addr]
	if !forceRPC && existing != nil && len(existing.Lines) > 0 && time.Since(existing.FetchedAt) < peekMinRefreshGap {
		return
	}
	a.peekInFlight[addr] = true
	if existing == nil {
		a.state.PeekCache[addr] = &state.PeekSnapshot{Addr: addr, Loading: true}
	} else {
		existing.Loading = true
		existing.Error = ""
	}

	go func() {
		rctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		res, err := c.ReadTerminal(rctx, addr, 8)
		a.post(func() {
			delete(a.peekInFlight, addr)
			if a.state.PeekCache == nil {
				a.state.PeekCache = make(map[string]*state.PeekSnapshot)
			}
			if err != nil {
				prev := a.state.PeekCache[addr]
				if prev != nil && len(prev.Lines) > 0 {
					prev.Loading = false
				} else {
					a.state.PeekCache[addr] = &state.PeekSnapshot{
						Addr:      addr,
						Error:     "preview unavailable",
						FetchedAt: time.Now(),
					}
				}
			} else {
				a.state.PeekCache[addr] = &state.PeekSnapshot{
					Addr:      addr,
					Lines:     parsePeekOutput(res.Text, peekMaxLines),
					FetchedAt: time.Now(),
				}
			}
			a.markDirty()
		})
	}()
}

func (a *App) scheduleDelayedPeekRefresh(ctx context.Context, addr string) {
	if addr == "" {
		return
	}
	go func() {
		timer := time.NewTimer(350 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		a.post(func() {
			a.refreshPeekForAddr(ctx, addr, true)
			a.markDirty()
		})
	}()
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
				a.state.SetToast("Send failed: "+err.Error(), true, 3*time.Second)
			} else {
				a.state.SetToast(fmt.Sprintf("Sent %s to %s", label, displayName), false, 2*time.Second)
				a.scheduleDelayedPeekRefresh(ctx, addr)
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
	a.state.Modal = &state.ModalState{
		Kind:        state.ModalInput,
		Title:       "Quick Reply · " + displayName,
		Prompt:      prompt,
		InputAction: state.InputSendToTerminal,
		TargetAddr:  addr,
		Extra:       displayName,
	}
}

// sendQuickReply delivers text + Enter via hc terminal.send (Force: true so blocked agents accept the reply)
// without switching away from the active workspace/pane.
func (a *App) sendQuickReply(ctx context.Context, addr, displayName, text string) {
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
	go func() {
		sctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		err := c.SendTerminal(sctx, addr, text, true)
		a.post(func() {
			if err != nil {
				a.state.SetToast("Reply failed: "+err.Error(), true, 3*time.Second)
			} else {
				a.state.SetToast("Replied to "+displayName, false, 2*time.Second)
				a.scheduleDelayedPeekRefresh(ctx, addr)
			}
			a.markDirty()
		})
	}()
}

// quickInterruptAgent sends Ctrl+C (terminal.interrupt) to addr without switching panes.
func (a *App) quickInterruptAgent(ctx context.Context, addr, displayName string) {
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
	go func() {
		sctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		err := c.InterruptTerminal(sctx, addr)
		a.post(func() {
			if err != nil {
				a.state.SetToast("Interrupt failed: "+err.Error(), true, 3*time.Second)
			} else {
				a.state.SetToast("Sent Ctrl+C to "+displayName, false, 2*time.Second)
				a.scheduleDelayedPeekRefresh(ctx, addr)
			}
			a.markDirty()
		})
	}()
}

// handleHerdPeekButton dispatches clicks on the Option D action chips inside the HERD Agent Peek card.
func (a *App) handleHerdPeekButton(ctx context.Context, btnID string) {
	e, ok := a.selectedHerdAgent()
	if !ok {
		return
	}
	switch btnID {
	case "peek:yes":
		a.quickApproveOrDeny(ctx, e.TerminalAddr, e.PaneName, e.Status, true)
	case "peek:no":
		a.quickApproveOrDeny(ctx, e.TerminalAddr, e.PaneName, e.Status, false)
	case "peek:reply":
		a.openQuickReplyModal(e.TerminalAddr, e.PaneName, e.Message)
	case "peek:interrupt":
		a.quickInterruptAgent(ctx, e.TerminalAddr, e.PaneName)
	case "peek:open":
		if !e.Mounted {
			if _, ok := a.state.MountSubAgent(e.Parent, e.TerminalAddr); ok {
				a.syncWhereLabels()
			}
		} else {
			a.state.FocusLocation(state.PaneLocation{
				WorkspaceIdx: e.WorkspaceIdx,
				TabIdx:       e.TabIdx,
				PaneID:       e.PaneID,
				TerminalAddr: e.TerminalAddr,
			})
		}
		a.state.MarkTerminalNotificationsRead(e.TerminalAddr)
		a.state.Mode = state.ModeNormal
		a.state.MobileInboxOpen = false
		a.recomputeAndSync(ctx)
	}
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

// openNotificationsModal opens the persistent Alert Inbox / Notification History modal (`prefix+i`).
func (a *App) openNotificationsModal(ctx context.Context) {
	filter := ""
	m := &state.ModalState{
		Kind:        state.ModalNotifications,
		Title:       "Alert Inbox",
		NotifFilter: filter,
	}
	a.state.Modal = m
	a.refreshSelectedNotificationPeek(ctx, m)
}

func (a *App) selectedNotification(m *state.ModalState) (state.Notification, bool) {
	if m == nil {
		return state.Notification{}, false
	}
	items := a.state.FilteredNotifications(m.NotifFilter, m.Query)
	if len(items) == 0 {
		return state.Notification{}, false
	}
	if m.Selected < 0 {
		m.Selected = 0
	}
	if m.Selected >= len(items) {
		m.Selected = len(items) - 1
	}
	return items[m.Selected], true
}

func (a *App) refreshSelectedNotificationPeek(ctx context.Context, m *state.ModalState) {
	if n, ok := a.selectedNotification(m); ok && n.Target.TerminalAddr != "" {
		a.refreshPeekForAddr(ctx, n.Target.TerminalAddr, false)
	}
}

func (a *App) handleNotificationsModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	items := a.state.FilteredNotifications(m.NotifFilter, m.Query)

	// Search filter input sub-mode (`/`).
	if m.PromptMode {
		switch ev.Key() {
		case tcell.KeyEscape:
			if m.Query != "" {
				m.Query = ""
				m.Selected = 0
			}
			m.PromptMode = false
			a.refreshSelectedNotificationPeek(ctx, m)
		case tcell.KeyEnter, tcell.KeyDown, tcell.KeyTab:
			m.PromptMode = false
			a.refreshSelectedNotificationPeek(ctx, m)
		case tcell.KeyCtrlU:
			m.Query = ""
			m.Selected = 0
			a.refreshSelectedNotificationPeek(ctx, m)
		case tcell.KeyBackspace, tcell.KeyBackspace2:
			runes := []rune(m.Query)
			if len(runes) > 0 {
				m.Query = string(runes[:len(runes)-1])
				m.Selected = 0
				a.refreshSelectedNotificationPeek(ctx, m)
			}
		case tcell.KeyRune:
			m.Query += string(ev.Rune())
			m.Selected = 0
			a.refreshSelectedNotificationPeek(ctx, m)
		}
		return
	}

	move := func(delta int) {
		if len(items) == 0 {
			return
		}
		m.Selected += delta
		if m.Selected < 0 {
			m.Selected = 0
		}
		if m.Selected >= len(items) {
			m.Selected = len(items) - 1
		}
		a.refreshSelectedNotificationPeek(ctx, m)
	}

	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyUp, tcell.KeyCtrlP:
		move(-1)
	case tcell.KeyDown, tcell.KeyCtrlN:
		move(1)
	case tcell.KeyTab:
		switch m.NotifFilter {
		case "":
			m.NotifFilter = "unread"
		case "unread":
			m.NotifFilter = "blocked"
		default:
			m.NotifFilter = ""
		}
		m.Selected = 0
		a.refreshSelectedNotificationPeek(ctx, m)
	case tcell.KeyEnter:
		a.handleNotificationsModalAction(ctx, m, "notif:jump")
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			a.state.Modal = nil
		case '/':
			m.PromptMode = true
		case 'j':
			move(1)
		case 'k':
			move(-1)
		case 'y':
			a.handleNotificationsModalAction(ctx, m, "notif:yes")
		case 'n':
			a.handleNotificationsModalAction(ctx, m, "notif:no")
		case 'r':
			a.handleNotificationsModalAction(ctx, m, "notif:reply")
		case 'd':
			a.handleNotificationsModalAction(ctx, m, "notif:dismiss")
		case 'C':
			a.handleNotificationsModalAction(ctx, m, "notif:clear")
		}
	}
}

func (a *App) handleNotificationsModalAction(ctx context.Context, m *state.ModalState, actionID string) {
	switch actionID {
	case "notif:all":
		m.NotifFilter = ""
		m.Selected = 0
		a.refreshSelectedNotificationPeek(ctx, m)
		return
	case "notif:unread":
		m.NotifFilter = "unread"
		m.Selected = 0
		a.refreshSelectedNotificationPeek(ctx, m)
		return
	case "notif:blocked":
		m.NotifFilter = "blocked"
		m.Selected = 0
		a.refreshSelectedNotificationPeek(ctx, m)
		return
	case "notif:clear":
		a.clearNotificationsAndSyncSeen()
		m.Selected = 0
		a.state.SetToast("Cleared alert inbox", false, 1500*time.Millisecond)
		return
	}

	n, ok := a.selectedNotification(m)
	if !ok {
		return
	}
	switch actionID {
	case "notif:jump":
		a.state.Modal = nil
		a.state.MarkTerminalNotificationsRead(n.Target.TerminalAddr)
		if a.state.FocusLocation(n.Target) {
			a.state.Mode = state.ModeNormal
			a.state.MobileInboxOpen = false
			a.recomputeAndSync(ctx)
		} else if loc, _, found := a.state.FindPaneByTerminal(n.Target.TerminalAddr); found && a.state.FocusLocation(loc) {
			a.state.Mode = state.ModeNormal
			a.state.MobileInboxOpen = false
			a.recomputeAndSync(ctx)
		} else {
			a.state.SetToast("Terminal no longer mounted", true, 2*time.Second)
		}
	case "notif:yes":
		a.quickApproveOrDeny(ctx, n.Target.TerminalAddr, n.TerminalName, n.Status, true)
	case "notif:no":
		a.quickApproveOrDeny(ctx, n.Target.TerminalAddr, n.TerminalName, n.Status, false)
	case "notif:reply":
		a.openQuickReplyModal(n.Target.TerminalAddr, n.TerminalName, n.Message)
	case "notif:dismiss":
		addr := n.Target.TerminalAddr
		a.state.DismissNotification(n.ID)
		if addr != "" && !a.state.HasUnreadNotification(addr) && a.isTerminalCurrentlyUnread(addr) {
			_, _, _ = a.applyTerminalReadUnread(addr, "read", false)
		}
		items := a.state.FilteredNotifications(m.NotifFilter, m.Query)
		if m.Selected >= len(items) && m.Selected > 0 {
			m.Selected = len(items) - 1
		}
		a.refreshSelectedNotificationPeek(ctx, m)
	}
}

// clearNotificationsAndSyncSeen clears Alert Inbox history and marks any unread terminals referenced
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
