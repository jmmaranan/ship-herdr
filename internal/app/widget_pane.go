package app

import (
	"context"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

func (a *App) hasVisibleFilesOrChangesWidget() bool {
	tab := a.state.CurrentTab()
	if tab == nil || tab.Layout == nil {
		return false
	}
	for _, pid := range tab.Layout.PaneIDs() {
		if p := tab.Panes[pid]; p != nil && p.IsWidget() && (p.Widget == state.WidgetFiles || p.Widget == state.WidgetChanges) {
			return true
		}
	}
	return false
}

func (a *App) focusedWidgetPane() *state.Pane {
	_, _, pane := a.state.FocusedPane()
	if pane != nil && pane.IsWidget() {
		return pane
	}
	return nil
}

func (a *App) dockPaneHasActiveTextInput() bool {
	if a.state.IsDrawerFocused() {
		return a.state.Drawer.Focus == int(ui.DrawerFocusFilter)
	}
	return false
}

func (a *App) widgetPaneHasActiveTextInput(pane *state.Pane) bool {
	if pane == nil || !pane.IsWidget() {
		return false
	}
	switch pane.Widget {
	case state.WidgetFiles, state.WidgetChanges:
		return a.state.Drawer.Focus == int(ui.DrawerFocusFilter)
	case state.WidgetBoard:
		return a.state.WidgetBoard != nil && a.state.WidgetBoard.SearchActive
	default:
		return false
	}
}

// focusLastTerminalPane returns focus to the last active PaneTerminal (or fallback terminal pane)
// in ModeNormal, per the Milestone 1A Esc rule for PaneWidget leaves.
func (a *App) focusLastTerminalPane(ctx context.Context) bool {
	if !a.state.FocusLastTerminalPane() {
		return false
	}
	a.returnFocusToTerminal()
	a.recomputeAndSync(ctx)
	return true
}

func (a *App) boardStateToModal(bs *state.BoardWidgetState) *state.ModalState {
	if bs == nil {
		bs = &state.BoardWidgetState{}
		a.state.WidgetBoard = bs
	}
	return &state.ModalState{
		Kind:              state.ModalBoard,
		Title:             "Agent Board",
		BoardCol:          bs.Col,
		BoardSearchActive: bs.SearchActive,
		Query:             bs.Query,
		BoardSel:          bs.Sel,
		BoardSelAddr:      bs.SelAddr,
		BoardScroll:       bs.Scroll,
		BoardShowShelved:  bs.ShowShelved,
		BoardShowAll:      bs.ShowAll,
	}
}

func (a *App) syncModalToBoardState(m *state.ModalState) {
	if m == nil {
		return
	}
	bs := a.state.WidgetBoard
	if bs == nil {
		bs = &state.BoardWidgetState{}
		a.state.WidgetBoard = bs
	}
	bs.Col = m.BoardCol
	bs.SearchActive = m.BoardSearchActive
	bs.Query = m.Query
	bs.Sel = m.BoardSel
	bs.SelAddr = m.BoardSelAddr
	bs.Scroll = m.BoardScroll
	bs.ShowShelved = m.BoardShowShelved
	bs.ShowAll = m.BoardShowAll
}

// closeWidgetPaneGuarded closes a tab-tiled PaneWidget leaf cleanly without a kill confirm modal,
// unless closing it would cascade to CloseWorkspace (last pane of last tab), in which case it
// opens the Close Workspace confirmation modal instead of silently deleting the workspace.
func (a *App) closeWidgetPaneGuarded(ctx context.Context, pane *state.Pane) {
	if pane == nil || !pane.IsWidget() {
		return
	}
	ws, tab, _ := a.state.FocusedPane()
	if ws != nil && tab != nil && len(ws.Tabs) == 1 && tab.Layout != nil && tab.Layout.PaneCount() == 1 {
		if m := a.confirmCloseWorkspaceModal(a.state.ActiveWorkspace); m != nil {
			a.state.Modal = m
			return
		}
		a.state.SetToast("Last pane in space — use close space", false, 2*time.Second)
		return
	}
	a.closeFocusedPaneNow(ctx, false)
}

// handleWidgetPaneKey routes a key event in ModeNormal to the focused PaneWidget.
// Enforces the Esc rule: inner sub-states (filter input, detail preview/diff, board search)
// dismiss first; at the widget's root state, Esc jumps focus straight back to LastTerminalPane.
func (a *App) handleWidgetPaneKey(ctx context.Context, pane *state.Pane, ev *tcell.EventKey) bool {
	if pane == nil || !pane.IsWidget() {
		return false
	}
	wg := a.geom.WidgetPanes[pane.ID]
	inTextInput := a.widgetPaneHasActiveTextInput(pane)
	if !inTextInput {
		switch ev.Key() {
		case tcell.KeyTab, tcell.KeyBacktab:
			inDetail := (pane.Widget == state.WidgetFiles || pane.Widget == state.WidgetChanges) && a.state.Drawer.ShowDetail
			if !inDetail && pane.Widget != state.WidgetBoard {
				if tab := a.state.CurrentTab(); tab != nil && tab.Layout != nil {
					if peers, _ := tab.Layout.StackPeers(pane.ID); len(peers) > 1 {
						delta := 1
						if ev.Key() == tcell.KeyBacktab {
							delta = -1
						}
						if next := tab.Layout.CycleStack(pane.ID, delta); next != 0 {
							if fp := tab.Panes[next]; fp != nil && fp.IsTerminal() {
								a.state.RecordLastTerminalFocused()
							}
							a.state.MarkFocusedSeen()
							a.state.StateDirty = true
							a.recomputeAndSync(ctx)
						}
					}
				}
				return true
			}
		case tcell.KeyRune:
			switch ev.Rune() {
			case 'q':
				a.closeWidgetPaneGuarded(ctx, pane)
				return true
			case 'z':
				// Keep HERD and Board z = snooze triage (matching the [z Snooze] chip);
				// other tab-tiled PaneWidgets toggle tab.Zoomed (prefix+z zooms everywhere).
				if pane.Widget != state.WidgetHerd && pane.Widget != state.WidgetBoard {
					if tab := a.state.CurrentTab(); tab != nil {
						tab.Zoomed = !tab.Zoomed
						if a.state.ZenZoomedTabID == tab.ID {
							a.state.ZenZoomedTabID = ""
						}
						a.state.StateDirty = true
						a.recomputeAndSync(ctx)
					}
					return true
				}
			case 'm', 'v':
				a.state.SetToast("Split/tabbed toggle applies to docked sidebars — use prefix+. to stack panes", false, 2200*time.Millisecond)
				return true
			}
		}
	}

	switch pane.Widget {
	case state.WidgetSpaces, state.WidgetHerd:
		if ev.Key() == tcell.KeyEscape {
			a.focusLastTerminalPane(ctx)
			return true
		}
		savedDock := a.state.FocusedDockPane
		savedSec := a.state.NavigateSection
		savedSR := a.geom.SidebarSpaceRows
		savedLR := a.geom.SidebarLowerRows
		savedEntries := a.geom.AgentEntries
		if pane.Widget == state.WidgetSpaces {
			a.state.FocusedDockPane = state.DockSpacesPaneID
			a.state.NavigateSection = 0
		} else {
			a.state.FocusedDockPane = state.DockHerdPaneID
			a.state.NavigateSection = 1
		}
		if wg != nil {
			if len(wg.SpaceRows) > 0 {
				a.geom.SidebarSpaceRows = wg.SpaceRows
			}
			if len(wg.HerdLowerRows) > 0 {
				a.geom.SidebarLowerRows = wg.HerdLowerRows
				a.geom.AgentEntries = wg.HerdEntries
			}
		}
		a.handleNavigateModeKey(ctx, ev)
		a.geom.SidebarSpaceRows = savedSR
		a.geom.SidebarLowerRows = savedLR
		a.geom.AgentEntries = savedEntries
		// Restore dock focus state so tab PaneWidgets remain focused in the active tab.
		a.state.FocusedDockPane = savedDock
		a.state.NavigateSection = savedSec
		return true

	case state.WidgetFiles, state.WidgetChanges:
		d := &a.state.Drawer
		wantTab := int(ui.DrawerTabFiles)
		if pane.Widget == state.WidgetChanges {
			wantTab = int(ui.DrawerTabChanges)
		}
		// Root Esc bounces straight back to LastTerminalPane.
		if ev.Key() == tcell.KeyEscape && d.Focus != int(ui.DrawerFocusFilter) && !d.ShowDetail {
			a.focusLastTerminalPane(ctx)
			return true
		}
		savedDock := a.state.FocusedDockPane
		savedOpen := d.Open
		savedTab := d.Tab
		savedGeom := a.geom.Drawer
		savedGeomOpen := a.geom.DrawerOpen

		d.Open = true
		d.Tab = wantTab
		if pane.Widget == state.WidgetChanges {
			a.state.FocusedDockPane = state.DockChangesPaneID
		} else {
			a.state.FocusedDockPane = state.DockFilesPaneID
		}
		a.geom.DrawerOpen = true
		if wg != nil {
			a.geom.Drawer = wg.Drawer
		}
		a.handleDrawerKey(ctx, ev)
		// Restore outer drawer visibility/tab and dock focus so the widget pane stays isolated.
		d.Open = savedOpen
		d.Tab = savedTab
		a.geom.Drawer = savedGeom
		a.geom.DrawerOpen = savedGeomOpen
		a.state.FocusedDockPane = savedDock
		return true

	case state.WidgetBoard:
		bs := a.state.WidgetBoard
		if bs == nil {
			bs = &state.BoardWidgetState{}
			a.state.WidgetBoard = bs
		}
		if ev.Key() == tcell.KeyEscape {
			if bs.SearchActive {
				bs.SearchActive = false
				return true
			}
			if strings.TrimSpace(bs.Query) != "" {
				bs.Query = ""
				m := a.boardStateToModal(bs)
				a.syncBoardAfterQueryChange(m)
				a.syncModalToBoardState(m)
				return true
			}
			a.focusLastTerminalPane(ctx)
			return true
		}
		m := a.boardStateToModal(bs)
		prevModal := a.state.Modal
		a.state.Modal = m
		a.handleBoardModalKey(ctx, m, ev)
		if a.state.Modal == nil {
			// Board closed/jumped (e.g. Enter focused an agent card).
			a.syncModalToBoardState(m)
			a.state.Modal = prevModal
			// If Esc tried to dismiss Board while not searching, focus LastTerminalPane.
			if ev.Key() == tcell.KeyEscape {
				a.focusLastTerminalPane(ctx)
			}
			return true
		}
		// Keep any secondary modal opened by board actions (e.g. ConfirmInterruptAgent or Input).
		if a.state.Modal == m {
			a.syncModalToBoardState(m)
			a.state.Modal = prevModal
		} else {
			a.syncModalToBoardState(m)
		}
		return true
	}
	return false
}

// handleWidgetPanePaste routes bracketed paste into an active PaneWidget filter/search field.
func (a *App) handleWidgetPanePaste(pane *state.Pane, clean string) bool {
	if pane == nil || !pane.IsWidget() || clean == "" {
		return false
	}
	switch pane.Widget {
	case state.WidgetFiles, state.WidgetChanges:
		if a.state.Drawer.Focus == int(ui.DrawerFocusFilter) {
			if pane.Widget == state.WidgetChanges && a.state.Drawer.HistoryMode {
				a.state.Drawer.HistoryFilter += clean
				a.clampHistorySelection()
			} else {
				a.state.Drawer.Filter += clean
				a.rebuildDrawerTreeEntries()
			}
			return true
		}
	case state.WidgetBoard:
		if a.state.WidgetBoard != nil && a.state.WidgetBoard.SearchActive {
			m := a.boardStateToModal(a.state.WidgetBoard)
			m.Query += clean
			a.syncBoardAfterQueryChange(m)
			a.syncModalToBoardState(m)
			return true
		}
	}
	return false
}

// handlePaneActionClick executes clicks on a PaneWidget frame's ⤢/⤡ zoom, ⋮ menu, or × close controls.
func (a *App) handlePaneActionClick(ctx context.Context, hit ui.PaneActionHit) bool {
	loc, pane, ok := a.state.FindPaneByID(hit.PaneID)
	if !ok || pane == nil {
		return false
	}
	ws := a.state.Workspaces[loc.WorkspaceIdx]
	tab := ws.Tabs[loc.TabIdx]
	switch hit.Action {
	case "zoom":
		if tab.Layout != nil && tab.Layout.Focus != hit.PaneID {
			a.state.FocusLocation(loc)
		}
		tab.Zoomed = !tab.Zoomed
		if tab.Zoomed {
			a.clearPanelZoom()
		}
		a.state.StateDirty = true
		a.recomputeAndSync(ctx)
		return true
	case "menu":
		a.openPaneListModal(hit.PaneID)
		a.anchorModalDesktop(hit.Rect.X, hit.Rect.Y)
		a.modalMouseDown = true
		return true
	case "close":
		a.closePaneByLocationWithKill(ctx, loc, hit.PaneID, false)
		return true
	}
	return false
}

func (a *App) handleWidgetPaneMouse(ctx context.Context, pane *state.Pane, x, y int, btn tcell.ButtonMask, mods tcell.ModMask) bool {
	_ = btn
	_ = mods
	if pane == nil || !pane.IsWidget() {
		return false
	}
	wg := a.geom.WidgetPanes[pane.ID]
	if wg == nil {
		return true
	}

	switch pane.Widget {
	case state.WidgetSpaces:
		for _, tHit := range wg.SpaceToggleRects {
			if tHit.Rect.Contains(x, y) && tHit.Index >= 0 && tHit.Index < len(wg.SpaceRows) {
				sr := wg.SpaceRows[tHit.Index]
				if sr.Kind == state.SidebarSpaceRowWorkspace && sr.WorkspaceIdx >= 0 && sr.WorkspaceIdx < len(a.state.Workspaces) {
					ws := a.state.Workspaces[sr.WorkspaceIdx]
					a.state.ToggleWorkspaceExpanded(ws.ID)
					a.recomputeAndSync(ctx)
					return true
				}
			}
		}
		for _, mHit := range wg.SpaceMenuRects {
			if mHit.Rect.Contains(x, y) && mHit.Index >= 0 && mHit.Index < len(wg.SpaceRows) {
				sr := wg.SpaceRows[mHit.Index]
				if sr.Kind == state.SidebarSpaceRowWorkspace && sr.WorkspaceIdx >= 0 && sr.WorkspaceIdx < len(a.state.Workspaces) {
					a.openWorkspaceRowActionsModal(sr.WorkspaceIdx)
					a.anchorModalDesktop(mHit.Rect.X, mHit.Rect.Y)
					a.modalMouseDown = true
					return true
				}
			}
		}
		for _, rHit := range wg.SpaceVisibleRows {
			if rHit.Rect.Contains(x, y) && rHit.Index >= 0 && rHit.Index < len(wg.SpaceRows) {
				sr := wg.SpaceRows[rHit.Index]
				a.state.SelectSpaceRow(wg.SpaceRows, rHit.Index)
				if sr.IsHeader() {
					a.state.ToggleSidebarGroupCollapse(sr.HeaderKey())
					a.recomputeAndSync(ctx)
					return true
				}
				if sr.WorkspaceIdx >= 0 && sr.WorkspaceIdx < len(a.state.Workspaces) {
					a.state.SwitchWorkspace(sr.WorkspaceIdx)
					if sr.Kind == state.SidebarSpaceRowTab && sr.TabIdx >= 0 {
						a.state.SwitchTab(sr.TabIdx)
					}
					a.returnFocusToTerminal()
					a.recomputeAndSync(ctx)
				}
				return true
			}
		}
		return true

	case state.WidgetHerd:
		for _, mHit := range wg.HerdMenuRects {
			if mHit.Rect.Contains(x, y) && mHit.Index >= 0 && mHit.Index < len(wg.HerdEntries) {
				a.openAgentRowActionsModal(wg.HerdEntries[mHit.Index])
				a.anchorModalDesktop(mHit.Rect.X, mHit.Rect.Y)
				a.modalMouseDown = true
				return true
			}
		}
		for _, rHit := range wg.HerdVisibleRows {
			if rHit.Rect.Contains(x, y) && rHit.Index >= 0 && rHit.Index < len(wg.HerdLowerRows) {
				row := wg.HerdLowerRows[rHit.Index]
				a.state.SelectAgentRow(wg.HerdLowerRows, rHit.Index)
				if row.Kind == state.SidebarRowGroupHeader {
					a.state.ToggleSidebarGroupCollapse(row.GroupKey)
					a.recomputeAndSync(ctx)
					return true
				}
				e := row.Entry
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
				a.returnFocusToTerminal()
				a.recomputeAndSync(ctx)
				return true
			}
		}
		return true

	case state.WidgetFiles, state.WidgetChanges:
		d := &a.state.Drawer
		wantTab := int(ui.DrawerTabFiles)
		if pane.Widget == state.WidgetChanges {
			wantTab = int(ui.DrawerTabChanges)
		}
		savedDock := a.state.FocusedDockPane
		savedOpen := d.Open
		savedTab := d.Tab
		savedGeom := a.geom.Drawer
		savedGeomOpen := a.geom.DrawerOpen

		d.Open = true
		d.Tab = wantTab
		a.geom.DrawerOpen = true
		a.geom.Drawer = wg.Drawer
		a.handleDrawerMouse(ctx, x, y, false)
		d.Open = savedOpen
		d.Tab = savedTab
		a.geom.Drawer = savedGeom
		a.geom.DrawerOpen = savedGeomOpen
		a.state.FocusedDockPane = savedDock
		return true

	case state.WidgetBoard:
		m := a.boardStateToModal(a.state.WidgetBoard)
		for _, b := range wg.Board.Buttons {
			if b.Rect.Contains(x, y) {
				if strings.HasPrefix(b.ID, "board:col:") {
					colIdx := int(b.ID[len("board:col:")] - '0')
					if colIdx >= 0 && colIdx <= 3 {
						m.BoardCol = colIdx
						m.BoardSearchActive = false
						a.syncModalToBoardState(m)
					}
					return true
				}
				if b.ID == "board:search" {
					m.BoardSearchActive = true
					a.syncModalToBoardState(m)
					return true
				}
				prevModal := a.state.Modal
				a.state.Modal = m
				a.handleBoardModalAction(ctx, m, b.ID)
				if a.state.Modal == nil || a.state.Modal == m {
					a.syncModalToBoardState(m)
					a.state.Modal = prevModal
				} else {
					a.syncModalToBoardState(m)
				}
				return true
			}
		}
		for _, row := range wg.Board.Rows {
			if row.Rect.Contains(x, y) {
				col := row.Index / 10000
				idx := row.Index % 10000
				if col >= 0 && col <= 3 {
					m.BoardCol = col
					m.BoardSel[col] = idx
					if row.Addr != "" {
						m.BoardSelAddr[col] = row.Addr
					}
					now := time.Now()
					colDiff := x - a.lastClickCol
					if colDiff < 0 {
						colDiff = -colDiff
					}
					if a.lastClickPane == pane.ID && a.lastClickRow == row.Index && colDiff <= 4 && now.Sub(a.lastClickAt) <= 450*time.Millisecond {
						cols, _ := a.boardColumnsForModal(m)
						if idx >= 0 && idx < len(cols[col].Entries) {
							a.syncModalToBoardState(m)
							a.focusBoardEntry(ctx, cols[col].Entries[idx])
							return true
						}
					}
					a.lastClickAt = now
					a.lastClickPane = pane.ID
					a.lastClickRow = row.Index
					a.lastClickCol = x
					a.syncModalToBoardState(m)
				}
				return true
			}
		}
		return true
	}
	return false
}

func (a *App) handleWidgetPaneWheel(pane *state.Pane, x, y int, up bool) bool {
	if pane == nil || !pane.IsWidget() {
		return false
	}
	delta := 3
	if up {
		delta = -3
	}
	switch pane.Widget {
	case state.WidgetSpaces:
		a.scrollSidebarSpacesBy(delta)
		return true
	case state.WidgetHerd:
		a.scrollSidebarHerdBy(delta)
		return true
	case state.WidgetFiles, state.WidgetChanges:
		wg := a.geom.WidgetPanes[pane.ID]
		if wg == nil {
			return false
		}
		savedGeom := a.geom.Drawer
		savedOpen := a.geom.DrawerOpen
		savedTab := a.state.Drawer.Tab
		if pane.Widget == state.WidgetChanges {
			a.state.Drawer.Tab = int(ui.DrawerTabChanges)
		} else {
			a.state.Drawer.Tab = int(ui.DrawerTabFiles)
		}
		a.geom.DrawerOpen = true
		a.geom.Drawer = wg.Drawer
		ok := a.handleDrawerWheel(x, y, up)
		a.state.Drawer.Tab = savedTab
		a.geom.Drawer = savedGeom
		a.geom.DrawerOpen = savedOpen
		return ok
	case state.WidgetBoard:
		bs := a.state.WidgetBoard
		if bs == nil {
			return false
		}
		col := bs.Col
		if col < 0 || col > 3 {
			col = 0
		}
		bs.Scroll[col] += delta
		if bs.Scroll[col] < 0 {
			bs.Scroll[col] = 0
		}
		return true
	}
	return false
}
