package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

func (a *App) openBoardModal() {
	m := &state.ModalState{
		Kind:  state.ModalBoard,
		Title: "Agent Board",
	}
	cols, _ := a.state.BuildBoardColumns(time.Now(), m.BoardShowShelved, m.BoardShowAll)
	for ci := 0; ci < 4; ci++ {
		if len(cols[ci].Entries) > 0 {
			m.BoardSel[ci] = 0
			m.BoardSelAddr[ci] = cols[ci].Entries[0].TerminalAddr
		}
	}
	// Auto-focus highest-priority column: Needs You -> Done (if any unread) -> first non-empty.
	switch {
	case len(cols[0].Entries) > 0:
		m.BoardCol = 0
	case func() bool {
		for _, e := range cols[2].Entries {
			if e.Unseen {
				return true
			}
		}
		return false
	}():
		m.BoardCol = 2
	default:
		for ci := 0; ci < 4; ci++ {
			if len(cols[ci].Entries) > 0 {
				m.BoardCol = ci
				break
			}
		}
	}
	a.state.Modal = m
	a.scheduleSnoozeWake()
}

// syncBoardColumnAnchor resolves or clamps the selection in column col and updates BoardSelAddr[col].
func (a *App) syncBoardColumnAnchor(m *state.ModalState, cols [4]state.BoardColumn, col int) {
	if m == nil || col < 0 || col > 3 {
		return
	}
	entries := cols[col].Entries
	if len(entries) == 0 {
		m.BoardSel[col] = 0
		m.BoardSelAddr[col] = ""
		return
	}
	if addr := m.BoardSelAddr[col]; addr != "" {
		for idx, e := range entries {
			if e.TerminalAddr == addr {
				m.BoardSel[col] = idx
				return
			}
		}
	}
	sel := m.BoardSel[col]
	if sel < 0 {
		sel = 0
	}
	if sel >= len(entries) {
		sel = len(entries) - 1
	}
	m.BoardSel[col] = sel
	m.BoardSelAddr[col] = entries[sel].TerminalAddr
}

func (a *App) boardColumnsForModal(m *state.ModalState) ([4]state.BoardColumn, int) {
	if m == nil {
		return [4]state.BoardColumn{}, 0
	}
	raw, shelved := a.state.BuildBoardColumns(time.Now(), m.BoardShowShelved, m.BoardShowAll)
	filtered, _, _ := state.FilterBoardColumns(raw, m.Query)
	return filtered, shelved
}

func (a *App) syncBoardAfterQueryChange(m *state.ModalState) {
	cols, _ := a.boardColumnsForModal(m)
	if m.BoardCol < 0 || m.BoardCol > 3 {
		m.BoardCol = 0
	}
	if len(cols[m.BoardCol].Entries) == 0 {
		for ci := 0; ci < 4; ci++ {
			if len(cols[ci].Entries) > 0 {
				m.BoardCol = ci
				break
			}
		}
	}
	for ci := 0; ci < 4; ci++ {
		a.syncBoardColumnAnchor(m, cols, ci)
	}
}

// selectedBoardEntry resolves the currently selected board card by terminal identity (BoardSelAddr)
// so live re-sorting cannot shift a triage action onto a different agent. If the anchored agent left
// this column since the user last selected it, movedOut is true and BoardSelAddr is re-anchored to
// the fallback entry so the user can confirm on the next keypress.
func (a *App) selectedBoardEntry(m *state.ModalState) (entry state.AgentEntry, cols [4]state.BoardColumn, ok bool, movedOut bool) {
	if m == nil {
		return state.AgentEntry{}, [4]state.BoardColumn{}, false, false
	}
	cols, _ = a.boardColumnsForModal(m)
	col := m.BoardCol
	if col < 0 || col > 3 {
		col = 0
		m.BoardCol = 0
	}
	entries := cols[col].Entries
	if len(entries) == 0 {
		m.BoardSel[col] = 0
		m.BoardSelAddr[col] = ""
		return state.AgentEntry{}, cols, false, false
	}
	if anchor := m.BoardSelAddr[col]; anchor != "" {
		for idx, e := range entries {
			if e.TerminalAddr == anchor {
				m.BoardSel[col] = idx
				return e, cols, true, false
			}
		}
	}
	// Either the anchored agent left this column, or an agent arrived in a previously-empty
	// column before any frame anchored it; re-anchor to the fallback entry and require confirmation.
	sel := m.BoardSel[col]
	if sel < 0 {
		sel = 0
	}
	if sel >= len(entries) {
		sel = len(entries) - 1
	}
	m.BoardSel[col] = sel
	m.BoardSelAddr[col] = entries[sel].TerminalAddr
	return entries[sel], cols, true, true
}

func (a *App) focusBoardEntry(ctx context.Context, e state.AgentEntry) {
	a.state.Modal = nil
	a.state.Mode = state.ModeNormal
	a.state.MobileInboxOpen = false
	if e.TerminalAddr != "" {
		a.state.MarkTerminalNotificationsRead(e.TerminalAddr)
	}
	if e.Mounted && e.PaneID != 0 {
		a.state.FocusLocation(state.PaneLocation{
			WorkspaceIdx: e.WorkspaceIdx,
			TabIdx:       e.TabIdx,
			PaneID:       e.PaneID,
			TerminalAddr: e.TerminalAddr,
		})
	}
	a.recomputeAndSync(ctx)
}

func (a *App) handleBoardModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	moveRow := func(delta int) {
		_, cols, _, _ := a.selectedBoardEntry(m)
		entries := cols[m.BoardCol].Entries
		if len(entries) == 0 {
			m.BoardSel[m.BoardCol] = 0
			m.BoardSelAddr[m.BoardCol] = ""
			return
		}
		sel := m.BoardSel[m.BoardCol] + delta
		if sel < 0 {
			sel = 0
		}
		if sel >= len(entries) {
			sel = len(entries) - 1
		}
		m.BoardSel[m.BoardCol] = sel
		m.BoardSelAddr[m.BoardCol] = entries[sel].TerminalAddr
	}
	selectCol := func(target int) {
		cols, _ := a.boardColumnsForModal(m)
		m.BoardCol = ((target % 4) + 4) % 4
		a.syncBoardColumnAnchor(m, cols, m.BoardCol)
	}

	if m.BoardSearchActive {
		switch ev.Key() {
		case tcell.KeyEscape:
			m.BoardSearchActive = false
			if m.Query != "" {
				m.Query = ""
				a.syncBoardAfterQueryChange(m)
			}
		case tcell.KeyEnter, tcell.KeyDown:
			m.BoardSearchActive = false
			a.syncBoardAfterQueryChange(m)
		case tcell.KeyBackspace, tcell.KeyBackspace2:
			runes := []rune(m.Query)
			if len(runes) > 0 {
				m.Query = string(runes[:len(runes)-1])
				a.syncBoardAfterQueryChange(m)
			}
		case tcell.KeyCtrlU:
			if m.Query != "" {
				m.Query = ""
				a.syncBoardAfterQueryChange(m)
			}
		case tcell.KeyRune:
			m.Query += string(ev.Rune())
			a.syncBoardAfterQueryChange(m)
		}
		return
	}

	switch ev.Key() {
	case tcell.KeyEscape:
		if strings.TrimSpace(m.Query) != "" {
			m.Query = ""
			a.syncBoardAfterQueryChange(m)
			return
		}
		a.state.Modal = nil
		a.scheduleSnoozeWake()
	case tcell.KeyLeft:
		selectCol(m.BoardCol - 1)
	case tcell.KeyRight, tcell.KeyTab:
		selectCol(m.BoardCol + 1)
	case tcell.KeyBacktab:
		selectCol(m.BoardCol - 1)
	case tcell.KeyUp, tcell.KeyCtrlP:
		moveRow(-1)
	case tcell.KeyDown, tcell.KeyCtrlN:
		moveRow(1)
	case tcell.KeyEnter:
		a.handleBoardModalAction(ctx, m, "board:focus")
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			a.state.Modal = nil
			a.scheduleSnoozeWake()
		case 'h':
			selectCol(m.BoardCol - 1)
		case 'l':
			selectCol(m.BoardCol + 1)
		case 'k':
			moveRow(-1)
		case 'j':
			moveRow(1)
		case '1', '2', '3', '4':
			selectCol(int(ev.Rune() - '1'))
		case 'y':
			a.handleBoardModalAction(ctx, m, "board:yes")
		case 'n':
			a.handleBoardModalAction(ctx, m, "board:no")
		case 'r':
			a.handleBoardModalAction(ctx, m, "board:reply")
		case 'R':
			a.handleBoardModalAction(ctx, m, "board:resume")
		case 'c', 'x':
			a.handleBoardModalAction(ctx, m, "board:interrupt")
		case '*':
			a.handleBoardModalAction(ctx, m, "board:pin")
		case 's', 'e':
			a.handleBoardModalAction(ctx, m, "board:settle")
		case 'z':
			a.handleBoardModalAction(ctx, m, "board:snooze")
		case '/':
			m.BoardSearchActive = true
		case 'S':
			a.handleBoardModalAction(ctx, m, "board:shelved")
		case 'a':
			a.handleBoardModalAction(ctx, m, "board:all")
		}
	}
}

func (a *App) handleBoardModalAction(ctx context.Context, m *state.ModalState, actionID string) {
	if m == nil {
		return
	}
	if strings.HasPrefix(actionID, "board:col:") {
		if idx, err := strconv.Atoi(strings.TrimPrefix(actionID, "board:col:")); err == nil && idx >= 0 && idx < 4 {
			m.BoardSearchActive = false
			cols, _ := a.boardColumnsForModal(m)
			m.BoardCol = idx
			a.syncBoardColumnAnchor(m, cols, idx)
		}
		return
	}
	switch actionID {
	case "board:search":
		m.BoardSearchActive = true
		return
	case "board:shelved":
		m.BoardSearchActive = false
		m.BoardShowShelved = !m.BoardShowShelved
		cols, _ := a.boardColumnsForModal(m)
		a.syncBoardColumnAnchor(m, cols, m.BoardCol)
		a.scheduleSnoozeWake()
		return
	case "board:all":
		m.BoardSearchActive = false
		m.BoardShowAll = !m.BoardShowAll
		cols, _ := a.boardColumnsForModal(m)
		a.syncBoardColumnAnchor(m, cols, m.BoardCol)
		return
	}

	e, _, ok, movedOut := a.selectedBoardEntry(m)
	if !ok {
		return
	}
	if movedOut {
		a.state.SetToast("Selected agent moved — press again to confirm", false, 2000*time.Millisecond)
		return
	}
	switch actionID {
	case "board:focus":
		a.focusBoardEntry(ctx, e)
	case "board:resume":
		if e.PendingResume == nil {
			return
		}
		if _, err := a.resumePaneAgent(ctx, e.TerminalAddr); err != nil {
			a.state.SetToast(err.Error(), !e.PendingResume.NeedsPick, 4*time.Second)
		} else {
			cols, _ := a.boardColumnsForModal(m)
			a.syncBoardColumnAnchor(m, cols, m.BoardCol)
		}
	case "board:yes":
		a.quickApproveOrDeny(ctx, e.TerminalAddr, e.PaneName, e.Status, true)
	case "board:no":
		a.quickApproveOrDeny(ctx, e.TerminalAddr, e.PaneName, e.Status, false)
	case "board:reply":
		a.openQuickReplyModal(e.TerminalAddr, e.PaneName, e.Message)
	case "board:interrupt":
		a.quickInterruptAgent(ctx, e.TerminalAddr, e.PaneName)
	case "board:pin":
		a.togglePinTerminal(e.TerminalAddr)
	case "board:settle":
		a.toggleSettleTerminal(e.TerminalAddr, e.PaneName, e.Status)
		cols, _ := a.boardColumnsForModal(m)
		a.syncBoardColumnAnchor(m, cols, m.BoardCol)
	case "board:snooze":
		a.cycleSnoozeTerminal(e.TerminalAddr, e.PaneName, e.Status)
		cols, _ := a.boardColumnsForModal(m)
		a.syncBoardColumnAnchor(m, cols, m.BoardCol)
	}
}

func (a *App) handleBoardCardClick(ctx context.Context, m *state.ModalState, hitIndex int, hitAddr string) {
	if m == nil {
		return
	}
	m.BoardSearchActive = false
	cols, _ := a.boardColumnsForModal(m)
	if hitAddr != "" {
		foundCol, foundIdx := -1, -1
		if hintCol, _ := ui.DecodeBoardHitIndex(hitIndex); hintCol >= 0 && hintCol < 4 {
			for idx, e := range cols[hintCol].Entries {
				if e.TerminalAddr == hitAddr {
					foundCol, foundIdx = hintCol, idx
					break
				}
			}
		}
		if foundCol < 0 {
			for ci := 0; ci < 4 && foundCol < 0; ci++ {
				for idx, e := range cols[ci].Entries {
					if e.TerminalAddr == hitAddr {
						foundCol, foundIdx = ci, idx
						break
					}
				}
			}
		}
		if foundCol < 0 {
			return
		}
		wasSelected := m.BoardCol == foundCol && m.BoardSelAddr[foundCol] == hitAddr
		m.BoardCol = foundCol
		m.BoardSel[foundCol] = foundIdx
		m.BoardSelAddr[foundCol] = hitAddr
		if wasSelected {
			a.focusBoardEntry(ctx, cols[foundCol].Entries[foundIdx])
		}
		return
	}

	col, idx := ui.DecodeBoardHitIndex(hitIndex)
	if col < 0 || col > 3 || idx < 0 || idx >= len(cols[col].Entries) {
		return
	}
	target := cols[col].Entries[idx]
	wasSelected := m.BoardCol == col && (m.BoardSelAddr[col] == target.TerminalAddr || (m.BoardSelAddr[col] == "" && m.BoardSel[col] == idx))
	m.BoardCol = col
	m.BoardSel[col] = idx
	m.BoardSelAddr[col] = target.TerminalAddr
	if wasSelected {
		a.focusBoardEntry(ctx, target)
	}
}

func (a *App) stopSnoozeTimer() {
	if a.snoozeTimer != nil {
		a.snoozeTimer.Stop()
		a.snoozeTimer = nil
	}
	a.snoozeTimerDue = time.Time{}
	a.snoozeTimerGen++
}

// scheduleSnoozeWake arms a zero-idle-CPU timer for the earliest timed snooze expiry
// (or a 1-minute countdown refresh while a `zz<rem>` badge is visible on screen).
// When no timed snooze is active, any existing timer is stopped.
func (a *App) scheduleSnoozeWake() {
	now := time.Now()
	countdownVisible := a.state.SidebarShelfExpanded ||
		(a.state.Modal != nil && a.state.Modal.Kind == state.ModalBoard && a.state.Modal.BoardShowShelved)
	var earliestDue time.Time
	for addr, t := range a.state.Terminals {
		if t == nil || !t.IsLive() {
			continue
		}
		st, _, _, _ := a.state.TerminalStatus(addr)
		snoozed, untilUnix, mode := state.ParseSnoozeLabel(t, st, now)
		if !snoozed || untilUnix <= 0 || mode == "change" {
			continue
		}
		exp := time.Unix(untilUnix, 0)
		due := exp.Add(50 * time.Millisecond)
		if countdownVisible {
			if rem := exp.Sub(now); rem > time.Minute {
				step := rem % time.Minute
				if step == 0 {
					step = time.Minute
				}
				if tick := now.Add(step + 50*time.Millisecond); tick.Before(due) {
					due = tick
				}
			}
		}
		if earliestDue.IsZero() || due.Before(earliestDue) {
			earliestDue = due
		}
	}
	if earliestDue.IsZero() {
		a.stopSnoozeTimer()
		return
	}
	due := earliestDue
	if a.snoozeTimer != nil && !a.snoozeTimerDue.IsZero() {
		diff := due.Sub(a.snoozeTimerDue)
		if diff < 0 {
			diff = -diff
		}
		if diff < 500*time.Millisecond {
			return
		}
	}
	a.stopSnoozeTimer()
	delay := time.Until(due)
	if delay < 50*time.Millisecond {
		delay = 50 * time.Millisecond
	}
	a.snoozeTimerDue = due
	gen := a.snoozeTimerGen
	a.snoozeTimer = time.AfterFunc(delay, func() {
		a.post(func() {
			if a.snoozeTimerGen != gen {
				return
			}
			a.snoozeTimer = nil
			a.snoozeTimerDue = time.Time{}
			if a.screen != nil {
				a.recomputeLayoutGeometry()
			} else {
				a.scheduleSnoozeWake()
			}
			a.markDirty()
		})
	})
}

func (a *App) setTerminalLabelsAsync(addr string, labels map[string]string) {
	if addr == "" || len(labels) == 0 {
		return
	}
	if t := a.state.Terminals[addr]; t != nil {
		if t.Labels == nil {
			t.Labels = make(map[string]string, len(labels))
		}
		for k, v := range labels {
			if v == "" {
				delete(t.Labels, k)
			} else {
				t.Labels[k] = v
			}
		}
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		return
	}
	cp := make(map[string]string, len(labels))
	for k, v := range labels {
		cp[k] = v
	}
	parentCtx := a.bgCtx()
	go func() {
		lctx, cancel := context.WithTimeout(parentCtx, 3*time.Second)
		defer cancel()
		if err := c.LabelTerminal(lctx, addr, cp); err != nil && parentCtx.Err() == nil {
			errMsg := err.Error()
			a.post(func() {
				a.reportRuntimeError("hc", "Failed to save label: "+errMsg, nil, 3*time.Second)
				a.markDirty()
			})
		}
	}()
}

// cycleSnoozeTerminal cycles `ship.snooze_until` across: +15m -> +1h -> until status change -> unsnooze.
func (a *App) cycleSnoozeTerminal(addr, displayName, curStatus string) {
	if addr == "" {
		return
	}
	if displayName == "" {
		displayName = addr
	}
	if w, _, _, _ := a.state.TerminalStatus(addr); w != "" {
		curStatus = w
	}
	if curStatus == "blocked" || curStatus == "error" {
		a.state.SetToast("Cannot snooze a blocked/error agent", true, 2200*time.Millisecond)
		return
	}
	now := time.Now()
	t := a.state.Terminals[addr]
	snoozed, untilUnix, mode := state.ParseSnoozeLabel(t, curStatus, now)

	var nextVal, toast string
	switch {
	case !snoozed:
		nextVal = fmt.Sprintf("15m:%d", now.Add(15*time.Minute).Unix())
		toast = fmt.Sprintf("Snoozed %s for 15m", displayName)
	case mode == "15m" || (mode == "until" && time.Unix(untilUnix, 0).Sub(now) <= 20*time.Minute):
		nextVal = fmt.Sprintf("1h:%d", now.Add(1*time.Hour).Unix())
		toast = fmt.Sprintf("Snoozed %s for 1h", displayName)
	case mode == "1h" || mode == "until":
		nextVal = "change:" + curStatus
		toast = fmt.Sprintf("Snoozed %s until status changes", displayName)
	default:
		nextVal = ""
		toast = fmt.Sprintf("Unsnoozed %s", displayName)
	}
	a.setTerminalLabelsAsync(addr, map[string]string{"ship.snooze_until": nextVal})
	a.scheduleSnoozeWake()
	a.state.SetToast(toast, false, 2200*time.Millisecond)
}

// toggleSettleTerminal toggles `ship.settled` on a done/idle agent to fold it into the shelf.
func (a *App) toggleSettleTerminal(addr, displayName, curStatus string) {
	if addr == "" {
		return
	}
	if displayName == "" {
		displayName = addr
	}
	if w, _, _, _ := a.state.TerminalStatus(addr); w != "" {
		curStatus = w
	}
	if curStatus == "working" || curStatus == "blocked" || curStatus == "error" {
		a.state.SetToast("Only done or idle agents can be settled", true, 2200*time.Millisecond)
		return
	}
	t := a.state.Terminals[addr]
	if state.IsTerminalSettled(t, curStatus) {
		a.setTerminalLabelsAsync(addr, map[string]string{"ship.settled": ""})
		a.state.SetToast("Unsettled "+displayName, false, 2*time.Second)
		return
	}
	a.setTerminalLabelsAsync(addr, map[string]string{"ship.settled": "1"})
	a.state.SetToast("Settled "+displayName+" into shelf", false, 2*time.Second)
}

// clearSnoozeSettleOnStatus auto-clears `ship.snooze_until` and `ship.settled` labels
// when a terminal transitions into blocked/error, resumes working, or changes away from
// a "change:<status>" snooze.
func (a *App) clearSnoozeSettleOnStatus(addr, prevState, newState string) {
	t := a.state.Terminals[addr]
	if t == nil || len(t.Labels) == 0 {
		return
	}
	updates := make(map[string]string)
	if raw := strings.TrimSpace(t.Labels["ship.snooze_until"]); raw != "" {
		clearSnooze := newState == "blocked" || newState == "error"
		if !clearSnooze && strings.HasPrefix(raw, "change:") {
			prev := strings.TrimSpace(strings.TrimPrefix(raw, "change:"))
			if newState != prev {
				clearSnooze = true
			}
		}
		if clearSnooze {
			updates["ship.snooze_until"] = ""
		}
	}
	if strings.TrimSpace(t.Labels["ship.settled"]) != "" {
		if newState == "working" || newState == "blocked" || newState == "error" || (newState == "done" && prevState != "done") {
			updates["ship.settled"] = ""
		}
	}
	if len(updates) > 0 {
		a.setTerminalLabelsAsync(addr, updates)
		a.scheduleSnoozeWake()
	}
}
