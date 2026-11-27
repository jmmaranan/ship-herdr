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

	// Only handle primary button press below.
	if btn&tcell.Button1 == 0 {
		return
	}

	// 1. Sidebar right border drag (resize sidebar width).
	if a.geom.SidebarResizeX >= 0 && x == a.geom.SidebarResizeX && y >= a.geom.SidebarRect.Y && y < a.geom.SidebarRect.Y+a.geom.SidebarRect.H {
		a.drag = mouseDragState{kind: dragSidebarWidth}
		return
	}

	// 2. Sidebar horizontal divider drag (resize workspaces / agents split).
	if a.geom.SidebarDividerRect.Contains(x, y) {
		a.drag = mouseDragState{kind: dragSidebarDivider}
		return
	}

	// 3. Sidebar `[+]` new workspace button.
	if a.geom.NewWSRect.Contains(x, y) {
		a.executeBinding(ctx, config.Binding{Action: config.ActionNewWorkspace})
		return
	}

	// 4. Sidebar workspace rows.
	for _, hit := range a.geom.WorkspaceRows {
		if hit.Rect.Contains(x, y) {
			a.state.Mode = state.ModeNormal
			a.state.SwitchWorkspace(hit.Index)
			a.recomputeAndSync(ctx)
			return
		}
	}

	// 5. Sidebar agent rows (mounted panes + unmounted child sub-agents).
	for _, hit := range a.geom.AgentRows {
		if hit.Rect.Contains(x, y) && hit.Index < len(a.geom.AgentEntries) {
			a.state.Mode = state.ModeNormal
			e := a.geom.AgentEntries[hit.Index]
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

	// 6. Tab bar hits.
	for _, hit := range a.geom.TabHits {
		if hit.Rect.Contains(x, y) {
			a.state.SwitchTab(hit.TabIdx)
			a.recomputeAndSync(ctx)
			return
		}
	}
	if a.geom.NewTabRect.Contains(x, y) {
		a.openLauncher(ctx)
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
