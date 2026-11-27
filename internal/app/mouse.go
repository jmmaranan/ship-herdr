package app

import (
	"context"
	"fmt"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/herdrdev/ship-herdr/internal/config"
	"github.com/herdrdev/ship-herdr/internal/layout"
	"github.com/herdrdev/ship-herdr/internal/state"
	"github.com/herdrdev/ship-herdr/internal/ui"
)

func (a *App) handleMouse(ctx context.Context, ev *tcell.EventMouse) {
	if a.state.Modal != nil && a.state.Modal.Kind != state.ModalNone {
		return
	}
	x, y := ev.Position()
	btn := ev.Buttons()

	// Mouse wheel: scroll scrollback (or pass SGR wheel to alt-screen program).
	if btn&tcell.WheelUp != 0 || btn&tcell.WheelDown != 0 {
		up := btn&tcell.WheelUp != 0
		a.handleMouseWheel(x, y, up)
		return
	}

	// Ongoing drag handling.
	if a.drag.kind != dragNone {
		if btn&tcell.Button1 == 0 {
			a.finishMouseDrag()
			return
		}
		a.updateMouseDrag(ctx, x, y)
		return
	}

	// Middle-click on a tab pill closes that tab (honoring confirm_close).
	if btn&tcell.Button2 != 0 {
		for _, hit := range a.geom.TabHits {
			if hit.Rect.Contains(x, y) {
				ws := a.state.CurrentWorkspace()
				if ws != nil && hit.TabIdx >= 0 && hit.TabIdx < len(ws.Tabs) {
					tab := ws.Tabs[hit.TabIdx]
					if a.cfg.ConfirmClose {
						a.state.Modal = &state.ModalState{
							Kind:           state.ModalConfirm,
							Title:          "Close Tab",
							ConfirmAction:  state.ConfirmCloseTab,
							ConfirmMessage: fmt.Sprintf("Close tab %q and kill its panes?", a.state.TabDisplayName(tab)),
							TargetWS:       a.state.ActiveWorkspace,
							TargetTab:      hit.TabIdx,
						}
					} else {
						a.closeTabNow(ctx, a.state.ActiveWorkspace, hit.TabIdx, true)
					}
				}
				return
			}
		}
		return
	}

	// Only handle primary button press below.
	if btn&tcell.Button1 == 0 {
		return
	}

	// 0. Mobile top-bar ☰ Inbox toggle button.
	if !a.geom.InboxButtonRect.Empty() && a.geom.InboxButtonRect.Contains(x, y) {
		a.state.MobileInboxOpen = !a.state.MobileInboxOpen
		if a.state.MobileInboxOpen {
			a.state.NavigateSection = 0
			a.state.SelectedWorkspace = a.state.ActiveWorkspace
			a.state.Mode = state.ModeNavigate
		} else if a.state.Mode == state.ModeNavigate {
			a.state.Mode = state.ModeNormal
		}
		a.recomputeAndSync(ctx)
		if a.state.MobileInboxOpen {
			a.ensureWorkspaceVisibleInSidebar(a.state.SelectedWorkspace)
		}
		return
	}

	// 1. Sidebar right border drag (resize sidebar width).
	if a.geom.SidebarResizeX >= 0 && x == a.geom.SidebarResizeX && y >= a.geom.SidebarRect.Y && y < a.geom.SidebarRect.Y+a.geom.SidebarRect.H {
		a.drag = mouseDragState{kind: dragSidebarWidth}
		return
	}

	// 2. Sidebar divider clickable badges (group / sort / attention filter) before divider drag.
	if !a.geom.SidebarGroupRect.Empty() && a.geom.SidebarGroupRect.Contains(x, y) {
		a.cfg.SidebarGroupBy = a.state.CycleSidebarGroupBy()
		a.recomputeAndSync(ctx)
		return
	}
	if !a.geom.SidebarSortRect.Empty() && a.geom.SidebarSortRect.Contains(x, y) {
		a.cfg.SidebarSortBy, a.cfg.SidebarSortDir = a.state.CycleSidebarSort()
		a.recomputeAndSync(ctx)
		return
	}
	if !a.geom.SidebarFilterRect.Empty() && a.geom.SidebarFilterRect.Contains(x, y) {
		a.cfg.SidebarAttentionOnly = a.state.ToggleSidebarAttentionOnly()
		a.recomputeAndSync(ctx)
		return
	}

	// 2b. Sidebar horizontal divider drag (resize workspaces / agents split).
	if a.geom.SidebarDividerRect.Contains(x, y) {
		a.drag = mouseDragState{kind: dragSidebarDivider}
		return
	}

	// 3. Sidebar `[+]` new workspace button.
	if a.geom.NewWSRect.Contains(x, y) {
		a.state.Mode = state.ModeNormal
		a.state.MobileInboxOpen = false
		a.executeBinding(ctx, config.Binding{Action: config.ActionNewWorkspace})
		return
	}

	// 4. Sidebar workspace rows.
	for _, hit := range a.geom.WorkspaceRows {
		if hit.Rect.Contains(x, y) {
			a.state.Mode = state.ModeNormal
			a.state.MobileInboxOpen = false
			a.state.SwitchWorkspace(hit.Index)
			a.ensureWorkspaceVisibleInSidebar(hit.Index)
			a.recomputeAndSync(ctx)
			return
		}
	}

	// 5. Lower sidebar rows (collapsible group headers + agent/terminal entries + sub-agents).
	for _, hit := range a.geom.SidebarVisibleRows {
		if hit.Rect.Contains(x, y) && hit.Index >= 0 && hit.Index < len(a.geom.SidebarLowerRows) {
			row := a.geom.SidebarLowerRows[hit.Index]
			if row.Kind == state.SidebarRowGroupHeader {
				a.state.ToggleSidebarGroupCollapse(row.GroupKey)
				a.recomputeAndSync(ctx)
				return
			}
			a.state.Mode = state.ModeNormal
			a.state.MobileInboxOpen = false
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
			a.recomputeAndSync(ctx)
			return
		}
	}

	// 6. Tab bar overflow scroll buttons & tab hits.
	if !a.geom.TabScrollLeftRect.Empty() && a.geom.TabScrollLeftRect.Contains(x, y) {
		if ws := a.state.CurrentWorkspace(); ws != nil && ws.TabScroll > 0 {
			ws.TabScroll--
			ws.TabScrollManual = true
			a.recomputeAndSync(ctx)
		}
		return
	}
	if !a.geom.TabScrollRightRect.Empty() && a.geom.TabScrollRightRect.Contains(x, y) {
		if ws := a.state.CurrentWorkspace(); ws != nil && a.geom.TabHasRight && ws.TabScroll+1 < len(ws.Tabs) {
			ws.TabScroll++
			ws.TabScrollManual = true
			a.recomputeAndSync(ctx)
		}
		return
	}
	for _, hit := range a.geom.TabHits {
		if hit.Rect.Contains(x, y) {
			a.state.Mode = state.ModeNormal
			a.state.MobileInboxOpen = false
			a.state.SwitchTab(hit.TabIdx)
			a.recomputeAndSync(ctx)
			return
		}
	}
	if a.geom.NewTabRect.Contains(x, y) {
		a.state.Mode = state.ModeNormal
		a.state.MobileInboxOpen = false
		a.openLauncher(ctx)
		return
	}

	// When the full-screen mobile Inbox drawer is open, never click through into underlying panes.
	if a.geom.MobileInboxOpen {
		return
	}

	// 6b. Clickable [1/N] pane-cycle badge in pane header (mobile auto-zoom or desktop zoom).
	if !a.geom.PaneCycleRect.Empty() && a.geom.PaneCycleRect.Contains(x, y) {
		if tab := a.state.CurrentTab(); tab != nil && tab.Layout != nil {
			tab.Layout.CycleNext()
			a.state.MarkFocusedSeen()
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
		}
		return
	}

	// 7. Split divider drag.
	for _, sb := range a.geom.SplitBorders {
		if sb.Dir == layout.SplitVertical && x == sb.Pos && y >= sb.Area.Y && y < sb.Area.Y+sb.Area.H {
			a.drag = mouseDragState{
				kind:      dragSplitBorder,
				splitPath: sb.Path,
				splitDir:  sb.Dir,
				splitArea: sb.Area,
			}
			return
		}
		if sb.Dir == layout.SplitHorizontal && y == sb.Pos && x >= sb.Area.X && x < sb.Area.X+sb.Area.W {
			a.drag = mouseDragState{
				kind:      dragSplitBorder,
				splitPath: sb.Path,
				splitDir:  sb.Dir,
				splitArea: sb.Area,
			}
			return
		}
	}

	// 8. Click inside a pane -> focus & begin text selection drag.
	for _, pr := range a.geom.Panes {
		if pr.Rect.Contains(x, y) {
			if tab := a.state.CurrentTab(); tab != nil {
				if tab.Layout.SetFocus(pr.ID) {
					a.state.MarkFocusedSeen()
					a.state.StateDirty = true
					a.recomputeAndSync(ctx)
				}
			}
			if pr.Inner.Contains(x, y) {
				if pvt := a.PaneVT(pr.ID); pvt != nil {
					pvt.ClearSelection()
					absRow := pvt.ViewportTopAbsRow() + (y - pr.Inner.Y)
					col := x - pr.Inner.X
					a.drag = mouseDragState{
						kind:      dragPaneSelect,
						paneID:    pr.ID,
						paneInner: pr.Inner,
						startRow:  absRow,
						startCol:  col,
					}
				}
			}
			return
		}
	}
}

func (a *App) updateMouseDrag(ctx context.Context, x, y int) {
	switch a.drag.kind {
	case dragSidebarWidth:
		w, _ := a.screen.Size()
		nw := x + 1
		if nw < 14 {
			nw = 14
		}
		if nw > w/2 {
			nw = w / 2
		}
		if nw != a.state.SidebarWidth {
			a.state.SidebarWidth = nw
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
		}
	case dragSidebarDivider:
		h := a.geom.SidebarRect.H
		if h > 6 {
			ratio := float64(y-a.geom.SidebarRect.Y) / float64(h)
			if ratio < 0.15 {
				ratio = 0.15
			}
			if ratio > 0.85 {
				ratio = 0.85
			}
			a.state.SidebarSplitRatio = ratio
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
		}
	case dragSplitBorder:
		tab := a.state.CurrentTab()
		if tab == nil || tab.Layout == nil {
			return
		}
		var ratio float64
		if a.drag.splitDir == layout.SplitVertical && a.drag.splitArea.W > 2 {
			ratio = float64(x-a.drag.splitArea.X) / float64(a.drag.splitArea.W-1)
		} else if a.drag.splitDir == layout.SplitHorizontal && a.drag.splitArea.H > 2 {
			ratio = float64(y-a.drag.splitArea.Y) / float64(a.drag.splitArea.H-1)
		} else {
			return
		}
		if tab.Layout.SetSplitRatio(a.drag.splitPath, ratio) {
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
		}
	case dragPaneSelect:
		pvt := a.PaneVT(a.drag.paneID)
		if pvt == nil {
			return
		}
		col := x - a.drag.paneInner.X
		row := y - a.drag.paneInner.Y
		if col < 0 {
			col = 0
		}
		if col >= a.drag.paneInner.W {
			col = a.drag.paneInner.W - 1
		}
		if row < 0 {
			row = 0
		}
		if row >= a.drag.paneInner.H {
			row = a.drag.paneInner.H - 1
		}
		absRow := pvt.ViewportTopAbsRow() + row
		if absRow != a.drag.startRow || col != a.drag.startCol {
			a.drag.moved = true
			pvt.SetSelection(a.drag.startRow, a.drag.startCol, absRow, col)
		}
	}
}

func (a *App) finishMouseDrag() {
	if a.drag.kind == dragPaneSelect && a.drag.moved {
		if pvt := a.PaneVT(a.drag.paneID); pvt != nil {
			if active, r0, c0, r1, c1 := pvt.SelectionBounds(); active {
				text := pvt.ExtractSelection(r0, c0, r1, c1, false)
				if text != "" {
					if err := ui.CopyToClipboard(text); err != nil {
						a.state.SetToast(fmt.Sprintf("Copied %d chars (OSC 52)", len(text)), false, 2*time.Second)
					} else {
						a.state.SetToast(fmt.Sprintf("Copied %d chars", len(text)), false, 2*time.Second)
					}
				}
			}
		}
	}
	a.drag = mouseDragState{}
}

func (a *App) handleMouseWheel(x, y int, up bool) {
	// 1. Sidebar Workspaces section scroll.
	if !a.geom.SidebarWSRect.Empty() && a.geom.SidebarWSRect.Contains(x, y) {
		wsListH := a.geom.SidebarWSRect.H - 1
		if wsListH < 0 {
			wsListH = 0
		}
		maxScroll := len(a.state.Workspaces) - wsListH
		if maxScroll < 0 {
			maxScroll = 0
		}
		if up {
			a.state.SidebarWSScroll -= 3
		} else {
			a.state.SidebarWSScroll += 3
		}
		if a.state.SidebarWSScroll < 0 {
			a.state.SidebarWSScroll = 0
		}
		if a.state.SidebarWSScroll > maxScroll {
			a.state.SidebarWSScroll = maxScroll
		}
		return
	}

	// 2. Sidebar Agents / Terminals section scroll.
	if !a.geom.SidebarAgentRect.Empty() && a.geom.SidebarAgentRect.Contains(x, y) {
		maxScroll := len(a.geom.SidebarLowerRows) - a.geom.SidebarAgentRect.H
		if maxScroll < 0 {
			maxScroll = 0
		}
		if up {
			a.state.SidebarAgentScroll -= 3
		} else {
			a.state.SidebarAgentScroll += 3
		}
		if a.state.SidebarAgentScroll < 0 {
			a.state.SidebarAgentScroll = 0
		}
		if a.state.SidebarAgentScroll > maxScroll {
			a.state.SidebarAgentScroll = maxScroll
		}
		return
	}

	// 3. Tab bar horizontal scroll.
	if !a.geom.TabBarRect.Empty() && a.geom.TabBarRect.Contains(x, y) {
		if ws := a.state.CurrentWorkspace(); ws != nil && len(ws.Tabs) > 1 {
			if up {
				if ws.TabScroll > 0 {
					ws.TabScroll--
					ws.TabScrollManual = true
				}
			} else if a.geom.TabHasRight && ws.TabScroll+1 < len(ws.Tabs) {
				ws.TabScroll++
				ws.TabScrollManual = true
			}
		}
		return
	}

	if a.geom.MobileInboxOpen {
		return
	}

	for _, pr := range a.geom.Panes {
		if !pr.Inner.Contains(x, y) {
			continue
		}
		pvt := a.PaneVT(pr.ID)
		if pvt == nil {
			return
		}
		if pvt.IsAltScreen() {
			// Forward SGR wheel event to full-screen app (vim, less, coding agents).
			a.runtimesMu.RLock()
			rt := a.runtimes[pr.ID]
			a.runtimesMu.RUnlock()
			if rt != nil && rt.stream != nil {
				btnCode := 65
				if up {
					btnCode = 64
				}
				seq := fmt.Sprintf("\x1b[<%d;%d;%dM", btnCode, (x-pr.Inner.X)+1, (y-pr.Inner.Y)+1)
				_ = rt.stream.SendInput([]byte(seq))
			}
			return
		}
		if up {
			pvt.ScrollBy(3)
		} else {
			pvt.ScrollBy(-3)
		}
		return
	}
}
