package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

func (a *App) resetModalDrag() {
	a.modalDragActive = false
	a.modalDragModal = nil
	a.modalDragMoved = false
	a.modalDragHitIdx = -1
	a.modalDragHitAddr = ""
}

func (a *App) handleMouse(ctx context.Context, ev *tcell.EventMouse) bool {
	// Swallow remaining held-button motion after a canceled pane mouse capture or
	// Ctrl/Alt+Click link open so the still-held gesture never repeats link opens,
	// triggers ship text selection, forwards a stray press, or clicks a modal.
	if a.mouseCapSwallow {
		btn := ev.Buttons()
		if btn&(tcell.Button1|tcell.Button2|tcell.Button3) == 0 {
			a.mouseCapSwallow = false
			if btn&(tcell.WheelUp|tcell.WheelDown|tcell.WheelLeft|tcell.WheelRight) == 0 {
				return false
			}
		} else {
			return false
		}
	}
	if a.state.Modal != nil && a.state.Modal.Kind != state.ModalNone {
		if a.mouseCapBtn >= 0 {
			a.cancelPaneMouseCapture()
			if ev.Buttons()&(tcell.Button1|tcell.Button2|tcell.Button3) == 0 {
				a.mouseCapSwallow = false
			}
			return false
		}
		a.mouseHoverPane = 0
		a.handleModalMouse(ctx, ev)
		return true
	}
	a.modalMouseDown = false
	a.resetModalDrag()
	x, y := ev.Position()
	btn := ev.Buttons()
	mods := ev.Modifiers()

	// Ongoing forwarded mouse press inside a mouse-tracking pane (drag & release).
	if a.mouseCapBtn >= 0 {
		col := x - a.mouseCapRect.X
		row := y - a.mouseCapRect.Y
		if col < 0 {
			col = 0
		} else if a.mouseCapRect.W > 0 && col >= a.mouseCapRect.W {
			col = a.mouseCapRect.W - 1
		}
		if row < 0 {
			row = 0
		} else if a.mouseCapRect.H > 0 && row >= a.mouseCapRect.H {
			row = a.mouseCapRect.H - 1
		}
		pvt := a.PaneVT(a.mouseCapPane)
		cw, ch := a.hostCellPixels()
		if btn&(tcell.Button1|tcell.Button2|tcell.Button3) == 0 {
			if pvt != nil {
				if seq := pvt.EncodeMouseEvent(a.mouseCapBtn, true, false, mods, col, row, cw, ch); len(seq) > 0 {
					a.sendPaneMouse(a.mouseCapPane, seq)
				}
			}
			a.mouseCapBtn = -1
			a.mouseCapPane = 0
			a.mouseHoverPane = 0
			return false
		}
		if col == a.mouseCapLastCol && row == a.mouseCapLastRow && mods == a.mouseCapLastMods {
			return false
		}
		a.mouseCapLastCol = col
		a.mouseCapLastRow = row
		a.mouseCapLastMods = mods
		if pvt != nil {
			if seq := pvt.EncodeMouseEvent(a.mouseCapBtn, false, true, mods, col, row, cw, ch); len(seq) > 0 {
				a.sendPaneMouse(a.mouseCapPane, seq)
			}
		}
		return false
	}

	// Mouse wheel: horizontal scroll (WheelLeft/WheelRight or Shift+Wheel) or vertical scrollback.
	if btn&(tcell.WheelLeft|tcell.WheelRight) != 0 {
		left := btn&tcell.WheelLeft != 0
		if a.tryForwardPaneMouseWheel(x, y, left, true, mods) {
			return false
		}
		a.handleDrawerWheelHorizontal(x, y, left)
		return true
	}
	if btn&tcell.WheelUp != 0 || btn&tcell.WheelDown != 0 {
		up := btn&tcell.WheelUp != 0
		if mods&tcell.ModShift != 0 && a.handleDrawerWheelHorizontal(x, y, up) {
			return true
		}
		return a.handleMouseWheel(x, y, up, mods)
	}

	// Ongoing drag handling.
	if a.drag.kind != dragNone {
		if btn&tcell.Button1 == 0 {
			a.finishMouseDrag(ctx)
			return true
		}
		a.updateMouseDrag(ctx, x, y)
		return true
	}

	// Right-click (Button2) or middle-click (Button3):
	// Forward to mouse-tracking panes first (unless Shift held); otherwise open ship menus.
	if btn&(tcell.Button2|tcell.Button3) != 0 {
		if handled, uiChanged := a.tryForwardPaneMousePress(ctx, x, y, btn, mods); handled {
			return uiChanged
		}
		for _, hit := range a.geom.TabHits {
			if hit.Rect.Contains(x, y) {
				if m := a.confirmCloseTabModal(a.state.ActiveWorkspace, hit.TabIdx); m != nil {
					a.state.Modal = m
					a.modalMouseDown = true
				}
				return true
			}
		}
		for _, hit := range a.geom.SidebarVisibleRows {
			if hit.Rect.Contains(x, y) && hit.Index >= 0 && hit.Index < len(a.geom.SidebarLowerRows) {
				row := a.geom.SidebarLowerRows[hit.Index]
				if row.Kind == state.SidebarRowEntry && row.Entry.TerminalAddr != "" {
					a.state.SelectAgentRow(a.geom.SidebarLowerRows, hit.Index)
					a.openAgentRowActionsModal(row.Entry)
					a.anchorModalDesktop(x, y)
					a.modalMouseDown = true
					return true
				}
			}
		}
		for _, hit := range a.geom.WorkspaceRows {
			if hit.Rect.Contains(x, y) && hit.Index >= 0 && hit.Index < len(a.state.Workspaces) {
				a.state.SelectedSpaceHeaderKey = ""
				a.state.SelectedWorkspace = hit.Index
				a.state.SelectedSpaceTab = -1
				a.openWorkspaceRowActionsModal(hit.Index)
				a.anchorModalDesktop(x, y)
				a.modalMouseDown = true
				return true
			}
		}
		return false
	}

	// Hover motion (ButtonNone) when a visible pane subscribed to DEC mode 1003.
	// Return false so high-frequency mouse movement does not trigger redundant TUI redraws.
	if btn == tcell.ButtonNone {
		a.tryForwardPaneMouseHover(x, y, mods)
		return false
	}

	// Only handle primary button press below.
	if btn&tcell.Button1 == 0 {
		return false
	}
	if handled, uiChanged := a.tryForwardPaneMousePress(ctx, x, y, tcell.Button1, mods); handled {
		return uiChanged
	}
	a.handlePrimaryClick(ctx, x, y, mods, false)
	return true
}

func (a *App) syncMouseMotionMode() {
	if !a.cfg.Mouse || a.screen == nil {
		return
	}
	wantMotion := false
	for _, pr := range a.geom.Panes {
		if pvt := a.PaneVT(pr.ID); pvt != nil && pvt.MouseAnyMotionEnabled() {
			wantMotion = true
			break
		}
	}
	if wantMotion == a.mouseMotionEnabled {
		return
	}
	a.mouseMotionEnabled = wantMotion
	if wantMotion {
		a.screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents | tcell.MouseMotionEvents)
	} else {
		a.screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents)
	}
}

func (a *App) sendPaneMouse(paneID layout.PaneID, seq []byte) {
	if len(seq) == 0 {
		return
	}
	if a.mouseSendFn != nil {
		a.mouseSendFn(paneID, seq)
		return
	}
	var stream *hc.Stream
	a.runtimesMu.RLock()
	if rt := a.runtimes[paneID]; rt != nil {
		stream = rt.stream
	}
	a.runtimesMu.RUnlock()
	if stream != nil {
		_ = stream.SendInput(seq)
	}
}

// cancelPaneMouseCapture sends a synthetic button-release sequence to the currently
// captured mouse-tracking pane (at its last known col/row/mods) and clears capture state
// so interrupting an active drag (e.g. opening a modal, switching modes, losing focus,
// disabling mouse, or suspending for $EDITOR) never leaves the inner app stuck mid-drag.
func (a *App) cancelPaneMouseCapture() {
	if a.mouseCapBtn >= 0 {
		if pvt := a.PaneVT(a.mouseCapPane); pvt != nil {
			cw, ch := a.hostCellPixels()
			if seq := pvt.EncodeMouseEvent(a.mouseCapBtn, true, false, a.mouseCapLastMods, a.mouseCapLastCol, a.mouseCapLastRow, cw, ch); len(seq) > 0 {
				a.sendPaneMouse(a.mouseCapPane, seq)
			}
		}
		a.mouseCapBtn = -1
		a.mouseCapPane = 0
		a.mouseCapSwallow = true
	}
	a.mouseHoverPane = 0
}

func (a *App) panesOverlayBlocked() bool {
	return a.geom.MobileInboxOpen || a.state.EffectivePanelZoom() != "" || (a.geom.DrawerOpen && a.geom.DrawerDock == ui.DockNone)
}

func (a *App) tryForwardPaneMousePress(ctx context.Context, x, y int, btn tcell.ButtonMask, mods tcell.ModMask) (handled bool, uiChanged bool) {
	if mods&tcell.ModShift != 0 || a.panesOverlayBlocked() {
		return false, false
	}
	if a.state.Mode != state.ModeNormal {
		return false, false
	}
	var xtermBtn int
	switch {
	case btn&tcell.Button1 != 0:
		xtermBtn = 0
	case btn&tcell.Button3 != 0:
		xtermBtn = 1 // tcell Button3 = middle button
	case btn&tcell.Button2 != 0:
		xtermBtn = 2 // tcell Button2 = right button
	default:
		return false, false
	}
	for _, pr := range a.geom.Panes {
		if state.IsDockPaneID(pr.ID) || !pr.Inner.Contains(x, y) {
			continue
		}
		if tab := a.state.CurrentTab(); tab != nil {
			if pane := tab.Panes[pr.ID]; pane != nil && pane.IsWidget() {
				return false, false
			}
		}
		pvt := a.PaneVT(pr.ID)
		if pvt == nil || pvt.IsScrolled() || !pvt.MouseTrackingEnabled() {
			return false, false
		}
		// Let Ctrl+Click / Alt+Click on detected links (URLs, OSC 8, file:line) fall
		// through to handlePrimaryClick -> openDetectedLink while preserving forwarding
		// on non-link cells (e.g. terminal-browser canvases or nvim).
		if btn&tcell.Button1 != 0 && mods&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			absRow := pvt.ViewportTopAbsRow() + (y - pr.Inner.Y)
			col := x - pr.Inner.X
			if _, ok := pvt.LinkAt(absRow, col); ok {
				return false, false
			}
		}
		if a.state.FocusedDockPane != 0 {
			a.state.ClearDockFocus()
			a.recomputeAndSync(ctx)
			uiChanged = true
		}
		if tab := a.state.CurrentTab(); tab != nil && tab.Layout != nil && tab.Layout.Focus != pr.ID {
			if tab.Layout.SetFocus(pr.ID) {
				a.state.MarkFocusedSeen()
				a.state.StateDirty = true
				a.recomputeAndSync(ctx)
				uiChanged = true
			}
		}
		col := x - pr.Inner.X
		row := y - pr.Inner.Y
		cw, ch := a.hostCellPixels()
		seq := pvt.EncodeMouseEvent(xtermBtn, false, false, mods, col, row, cw, ch)
		if len(seq) == 0 {
			return false, uiChanged
		}
		a.sendPaneMouse(pr.ID, seq)
		if tab := a.state.CurrentTab(); tab != nil {
			if pane := tab.Panes[pr.ID]; pane != nil && pane.TerminalAddr != "" {
				a.recordHumanPaneMouse(pane.TerminalAddr)
			}
		}
		a.mouseCapPane = pr.ID
		a.mouseCapBtn = xtermBtn
		a.mouseCapRect = pr.Inner
		a.mouseCapLastCol = col
		a.mouseCapLastRow = row
		a.mouseCapLastMods = mods
		a.mouseHoverPane = 0
		return true, uiChanged
	}
	return false, false
}

func (a *App) tryForwardPaneMouseHover(x, y int, mods tcell.ModMask) {
	if mods&tcell.ModShift != 0 || a.state.Mode != state.ModeNormal || a.panesOverlayBlocked() {
		a.mouseHoverPane = 0
		return
	}
	for _, pr := range a.geom.Panes {
		if state.IsDockPaneID(pr.ID) || !pr.Inner.Contains(x, y) {
			continue
		}
		if tab := a.state.CurrentTab(); tab != nil {
			if pane := tab.Panes[pr.ID]; pane != nil && pane.IsWidget() {
				return
			}
		}
		pvt := a.PaneVT(pr.ID)
		if pvt == nil || pvt.IsScrolled() || !pvt.MouseAnyMotionEnabled() {
			a.mouseHoverPane = 0
			return
		}
		col := x - pr.Inner.X
		row := y - pr.Inner.Y
		if a.mouseHoverPane == pr.ID && a.mouseHoverCol == col && a.mouseHoverRow == row && a.mouseHoverMods == mods {
			return
		}
		a.mouseHoverPane = pr.ID
		a.mouseHoverCol = col
		a.mouseHoverRow = row
		a.mouseHoverMods = mods
		cw, ch := a.hostCellPixels()
		if seq := pvt.EncodeMouseEvent(3, false, true, mods, col, row, cw, ch); len(seq) > 0 {
			a.sendPaneMouse(pr.ID, seq)
		}
		return
	}
	a.mouseHoverPane = 0
}

func (a *App) tryForwardPaneMouseWheel(x, y int, firstDir, horiz bool, mods tcell.ModMask) bool {
	if a.panesOverlayBlocked() {
		return false
	}
	for _, pr := range a.geom.Panes {
		if state.IsDockPaneID(pr.ID) || !pr.Inner.Contains(x, y) {
			continue
		}
		if tab := a.state.CurrentTab(); tab != nil {
			if pane := tab.Panes[pr.ID]; pane != nil && pane.IsWidget() {
				return false
			}
		}
		pvt := a.PaneVT(pr.ID)
		if pvt == nil || pvt.IsScrolled() {
			return false
		}
		// Shift+Wheel on non-fullscreen (main-screen) mouse-tracking panes bypasses
		// forwarding so users can scroll ship's pane scrollback; alt-screen apps
		// (nvim, htop, less) still receive Shift+Wheel as expected.
		if mods&tcell.ModShift != 0 && !pvt.IsAltScreen() {
			return false
		}
		if !pvt.MouseTrackingEnabled() && !(pvt.IsAltScreen() && !horiz) {
			return false
		}
		btnCode := 65
		if horiz {
			if firstDir {
				btnCode = 66
			} else {
				btnCode = 67
			}
		} else if firstDir {
			btnCode = 64
		}
		cw, ch := a.hostCellPixels()
		seq := pvt.EncodeMouseEvent(btnCode, false, false, mods, x-pr.Inner.X, y-pr.Inner.Y, cw, ch)
		if len(seq) == 0 && pvt.IsAltScreen() && !horiz {
			seq = []byte(fmt.Sprintf("\x1b[<%d;%d;%dM", btnCode, (x-pr.Inner.X)+1, (y-pr.Inner.Y)+1))
		}
		if len(seq) > 0 {
			a.sendPaneMouse(pr.ID, seq)
			return true
		}
		return false
	}
	return false
}

func (a *App) handlePrimaryClick(ctx context.Context, x, y int, mods tcell.ModMask, skipTouchDrag bool) {
	// On mobile, pressing inside a scrollable panel list body (Spaces, Herd, Files, Changes, Detail)
	// starts a touch-drag scroll gesture; if released without dragging, the tap replays cleanly.
	// Exclude interactive drawer controls (buttons, HScrollRect, DividerRect) so horizontal
	// scrubbing and button taps work directly without entering touch-drag capture.
	if a.geom.IsMobile && !skipTouchDrag {
		var touchTarget string
		dg := a.geom.Drawer
		hitDrawerControl := false
		if a.geom.DrawerOpen {
			if (!dg.HScrollRect.Empty() && dg.HScrollRect.Contains(x, y)) ||
				(!dg.DividerRect.Empty() && dg.DividerRect.Contains(x, y)) {
				hitDrawerControl = true
			} else {
				for _, b := range dg.Buttons {
					if b.Rect.Contains(x, y) {
						hitDrawerControl = true
						break
					}
				}
			}
		}
		switch {
		case a.geom.MobileInboxOpen && !a.geom.SidebarWSRect.Empty() && y > a.geom.SidebarWSRect.Y && a.geom.SidebarWSRect.Contains(x, y):
			touchTarget = "spaces"
		case a.geom.MobileInboxOpen && !a.geom.SidebarAgentRect.Empty() && a.geom.SidebarAgentRect.Contains(x, y):
			touchTarget = "herd"
		case !hitDrawerControl && a.geom.DrawerOpen && !dg.DetailRect.Empty() && y > dg.DetailRect.Y && dg.DetailRect.Contains(x, y):
			touchTarget = "detail"
		case !hitDrawerControl && a.geom.DrawerOpen && !dg.FilesListRect.Empty() && dg.FilesListRect.Contains(x, y):
			touchTarget = "files"
		case !hitDrawerControl && a.geom.DrawerOpen && !dg.ChangesListRect.Empty() && dg.ChangesListRect.Contains(x, y):
			touchTarget = "changes"
		}
		if touchTarget != "" {
			a.drag = mouseDragState{
				kind:        dragMobileTouchScroll,
				startCol:    x,
				startRow:    y,
				lastRow:     y,
				touchTarget: touchTarget,
			}
			return
		}
	}

	focusSidebar := func(section int) {
		dockID := state.DockSpacesPaneID
		if section == 1 {
			dockID = state.DockHerdPaneID
		}
		a.state.FocusDockPane(dockID)
		if section == 0 || section == 1 {
			a.state.NavigateSection = section
			if ui.EffectiveSidebarPanelMode(a.state, a.geom.IsMobile) == "tabbed" {
				a.state.SidebarActiveTab = section
			}
		}
		if a.state.NavigateSection == 0 {
			if a.state.SelectedWorkspace < 0 || a.state.SelectedWorkspace >= len(a.state.Workspaces) {
				a.state.SelectedWorkspace = a.state.ActiveWorkspace
			}
		} else {
			a.state.SyncSelectedAgentRow(a.geom.SidebarLowerRows)
		}
	}

	// 0. Persistent Spaces (SPACES/HERD) panel focus-first toggle button (mobile Inbox or desktop sidebar).
	if !a.geom.InboxButtonRect.Empty() && a.geom.InboxButtonRect.Contains(x, y) {
		a.toggleSpacesPanel(ctx, a.state.IsSidebarFocused())
		return
	}

	// 0b. Single right-aligned Files/Changes panel toggle button (mirrors ▤ Spaces on the left).
	if !a.geom.DrawerButtonRect.Empty() && a.geom.DrawerButtonRect.Contains(x, y) {
		a.toggleDrawerPanel(ctx)
		return
	}

	// 0c. Mobile M3 Bottom Navigation Bar (Ship / Spaces / Herd / Code).
	if !a.geom.MobileNavRect.Empty() && a.geom.MobileNavRect.Contains(x, y) {
		for _, b := range a.geom.MobileNavButtons {
			if b.Rect.Contains(x, y) {
				a.handleMobileNavButton(ctx, b.ID)
				return
			}
		}
		return
	}

	// 0d. Mobile docked contextual toolbar (Code detail / Copy / Resize).
	if !a.geom.MobileActionBarRect.Empty() && a.geom.MobileActionBarRect.Contains(x, y) {
		for _, b := range a.geom.MobileActionButtons {
			if b.Rect.Contains(x, y) {
				a.handleMobileActionButton(ctx, b.ID)
				return
			}
		}
		return
	}

	// 0e. Desktop collapsed M3 Navigation Rail (FAB +, Spaces, Herd, Code, Alerts, Expand »).
	if !a.geom.NavRailRect.Empty() && a.geom.NavRailRect.Contains(x, y) {
		for _, b := range a.geom.NavRailButtons {
			if b.Rect.Contains(x, y) {
				a.handleDesktopNavRailButton(ctx, b.ID)
				return
			}
		}
		return
	}
	if !a.geom.CodeRailRect.Empty() && a.geom.CodeRailRect.Contains(x, y) {
		for _, b := range a.geom.CodeRailButtons {
			if b.Rect.Contains(x, y) {
				a.handleDesktopCodeRailButton(ctx, b.ID)
				return
			}
		}
		return
	}

	// 1. Sidebar outer border drag (Left/Right width or Top/Bottom height).
	if !skipTouchDrag {
		sbResizeMinY := a.geom.SidebarResizeMinY
		if sbResizeMinY < a.geom.SidebarRect.Y {
			sbResizeMinY = a.geom.SidebarRect.Y
		}
		onSidebarBoxY := y >= sbResizeMinY && y < a.geom.SidebarRect.Y+a.geom.SidebarRect.H
		if !a.geom.SidebarWSBoxRect.Empty() && !a.geom.SidebarAgentBoxRect.Empty() {
			wsB := a.geom.SidebarWSBoxRect
			agB := a.geom.SidebarAgentBoxRect
			onSidebarBoxY = (y >= wsB.Y && y < wsB.Y+wsB.H) || (y >= agB.Y && y < agB.Y+agB.H)
		}
		if a.geom.SidebarResizeX >= 0 && x == a.geom.SidebarResizeX && onSidebarBoxY {
			prevW := a.state.SidebarWidth
			if prevW < sidebarMinWidth {
				prevW = 30
			}
			a.drag = mouseDragState{kind: dragSidebarWidth, preCollapseSize: prevW}
			return
		}
		if a.geom.SidebarResizeY >= 0 && y == a.geom.SidebarResizeY && x >= a.geom.SidebarRect.X && x < a.geom.SidebarRect.X+a.geom.SidebarRect.W {
			prevH := a.state.SidebarHeight
			if prevH < sidebarMinHeight {
				prevH = 10
			}
			a.drag = mouseDragState{kind: dragSidebarHeight, preCollapseSize: prevH}
			return
		}
	}

	// 1b. Sidebar close ✕, zoom toggle, split/tabbed mode toggle, & SPACES/HERD tabs.
	sbHeaderAboveBox := !a.geom.IsMobile && a.geom.SidebarRect.Y == 1 && a.geom.SidebarResizeMinY == a.geom.SidebarRect.Y+1
	sbEffY := y
	if sbHeaderAboveBox && y == 0 && x >= a.geom.SidebarRect.X && x < a.geom.SidebarRect.X+a.geom.SidebarRect.W {
		sbEffY = 1
	}
	if !a.geom.SidebarCloseRect.Empty() && a.geom.SidebarCloseRect.Contains(x, sbEffY) {
		a.clearPanelZoom()
		if a.geom.IsMobile {
			a.state.MobileInboxOpen = false
			if a.state.IsSidebarFocused() {
				a.state.ClearDockFocus()
			}
		} else {
			a.state.SidebarVisible = false
			a.cfg.SidebarVisible = false
			a.state.StateDirty = true
			if a.state.IsSidebarFocused() {
				a.state.ClearDockFocus()
			}
		}
		a.recomputeAndSync(ctx)
		return
	}
	if !a.geom.SidebarZoomRect.Empty() && a.geom.SidebarZoomRect.Contains(x, sbEffY) {
		if !a.geom.IsMobile {
			a.setPanelZoom(ctx, "sidebar", "toggle")
		}
		return
	}
	if !a.geom.SidebarMenuRect.Empty() && a.geom.SidebarMenuRect.Contains(x, sbEffY) {
		a.openLeftDrawerMenuModal()
		a.anchorModalDesktop(a.geom.SidebarMenuRect.X+a.geom.SidebarMenuRect.W/2, a.geom.SidebarMenuRect.Y)
		a.modalMouseDown = true
		return
	}
	if !a.geom.SidebarModeRect.Empty() && a.geom.SidebarModeRect.Contains(x, sbEffY) {
		focusSidebar(a.state.NavigateSection)
		a.toggleSidebarPanelMode(ctx)
		return
	}
	sbTabX := x
	if sbHeaderAboveBox && sbEffY == a.geom.SidebarRect.Y && x == a.geom.SidebarRect.X {
		sbTabX = a.geom.SidebarRect.X + 1
	}
	sbGap := 0
	if sbHeaderAboveBox && !a.geom.SidebarTabSpacesRect.Empty() && !a.geom.SidebarTabHerdRect.Empty() &&
		a.geom.SidebarTabHerdRect.Y == a.geom.SidebarTabSpacesRect.Y {
		if gap := a.geom.SidebarTabHerdRect.X - (a.geom.SidebarTabSpacesRect.X + a.geom.SidebarTabSpacesRect.W); gap > 0 {
			sbGap = gap
		}
	}
	sbTabContains := func(r layout.Rect, extraW int) bool {
		if r.Empty() {
			return false
		}
		if sbTabX < r.X || sbTabX >= r.X+r.W+extraW {
			return false
		}
		if sbEffY == r.Y {
			return true
		}
		return sbHeaderAboveBox && y == r.Y+1 && x > a.geom.SidebarRect.X && x < a.geom.SidebarRect.X+a.geom.SidebarRect.W-1
	}
	if sbTabContains(a.geom.SidebarTabSpacesRect, sbGap) {
		a.state.SidebarActiveTab = 0
		focusSidebar(0)
		a.recomputeAndSync(ctx)
		return
	}
	if sbTabContains(a.geom.SidebarTabHerdRect, 0) {
		a.state.SidebarActiveTab = 1
		a.selectFirstHerdEntryIfNeeded()
		focusSidebar(1)
		a.recomputeAndSync(ctx)
		return
	}

	// 2. Sidebar divider clickable badges (group / sort / attention filter) before divider drag.
	if !a.geom.SidebarGroupRect.Empty() && a.geom.SidebarGroupRect.Contains(x, y) {
		focusSidebar(1)
		a.cfg.SidebarGroupBy = a.state.CycleSidebarGroupBy()
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarGroupToast(a.cfg.SidebarGroupBy), false, 1800*time.Millisecond)
		return
	}
	if !a.geom.SidebarSortRect.Empty() && a.geom.SidebarSortRect.Contains(x, y) {
		focusSidebar(1)
		a.cfg.SidebarSortBy, a.cfg.SidebarSortDir = a.state.CycleSidebarSort()
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarSortToast(a.cfg.SidebarSortBy, a.cfg.SidebarSortDir), false, 1800*time.Millisecond)
		return
	}
	if !a.geom.SidebarFilterRect.Empty() && a.geom.SidebarFilterRect.Contains(x, y) {
		focusSidebar(1)
		a.cfg.SidebarAttentionOnly = a.state.ToggleSidebarAttentionOnly()
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarFilterToast(a.cfg.SidebarAttentionOnly), false, 1800*time.Millisecond)
		return
	}

	// 2b. Sidebar divider drag (resize workspaces / agents split) also focuses HERD.
	// Allow dragging either the HERD header row or the rounded border seam between SPACES and HERD boxes.
	hitSidebarDivider := a.geom.SidebarDividerRect.Contains(x, y)
	if !hitSidebarDivider && !a.geom.SidebarDividerVertical && !a.geom.SidebarAgentBoxRect.Empty() &&
		x >= a.geom.SidebarAgentBoxRect.X && x < a.geom.SidebarAgentBoxRect.X+a.geom.SidebarAgentBoxRect.W &&
		(y == a.geom.SidebarAgentBoxRect.Y || y == a.geom.SidebarAgentBoxRect.Y-1) {
		hitSidebarDivider = true
	}
	if hitSidebarDivider {
		focusSidebar(1)
		if !skipTouchDrag {
			a.drag = mouseDragState{kind: dragSidebarDivider}
		}
		return
	}

	// 3. Sidebar `+` new workspace button.
	if a.geom.NewWSRect.Contains(x, y) {
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.executeBinding(ctx, config.Binding{Action: config.ActionNewWorkspace})
		a.modalMouseDown = true
		return
	}

	// 4. Sidebar SPACES accordion: trailing ⋮ menu, chevron / tab-count toggle, then workspace or nested tab rows.
	for _, hit := range a.geom.WorkspaceMenuRects {
		if hit.Rect.Contains(x, y) && hit.Index >= 0 && hit.Index < len(a.state.Workspaces) {
			a.state.SelectedSpaceHeaderKey = ""
			a.state.SelectedWorkspace = hit.Index
			a.state.SelectedSpaceTab = -1
			a.openWorkspaceRowActionsModal(hit.Index)
			a.anchorModalDesktop(hit.Rect.X+hit.Rect.W/2, hit.Rect.Y)
			a.modalMouseDown = true
			return
		}
	}
	for _, hit := range a.geom.WorkspaceToggleRects {
		if hit.Rect.Contains(x, y) && hit.Index >= 0 && hit.Index < len(a.state.Workspaces) {
			ws := a.state.Workspaces[hit.Index]
			a.state.SelectedSpaceHeaderKey = ""
			a.state.SelectedWorkspace = hit.Index
			a.state.SelectedSpaceTab = -1
			a.state.ToggleWorkspaceExpanded(ws.ID)
			focusSidebar(0)
			a.recomputeAndSync(ctx)
			return
		}
	}
	for _, hit := range a.geom.SidebarSpaceVisibleRows {
		if !hit.Rect.Contains(x, y) || hit.Index < 0 || hit.Index >= len(a.geom.SidebarSpaceRows) {
			continue
		}
		sr := a.geom.SidebarSpaceRows[hit.Index]
		if sr.IsHeader() {
			gKey := sr.HeaderKey()
			a.state.SelectedSpaceHeaderKey = gKey
			a.state.SelectedSpaceTab = -1
			focusSidebar(0)
			if sr.Kind == state.SidebarSpaceRowMachineHeader {
				a.activateSpaceMachineHeader(ctx, sr)
			} else {
				a.state.ToggleSidebarGroupCollapse(gKey)
				a.recomputeAndSync(ctx)
			}
			return
		}
		a.state.SelectedSpaceHeaderKey = ""
		if sr.Kind == state.SidebarSpaceRowTab {
			a.state.SwitchWorkspace(sr.WorkspaceIdx)
			a.state.SwitchTab(sr.TabIdx)
			a.state.SelectedWorkspace = sr.WorkspaceIdx
			a.state.SelectedSpaceTab = sr.TabIdx
			a.ensureSelectedSpaceRowVisible()
			if a.geom.MobileInboxOpen {
				a.returnFocusToTerminal()
				a.state.MobileInboxOpen = false
			} else {
				focusSidebar(0)
			}
			a.recomputeAndSync(ctx)
			if !a.geom.IsMobile && !skipTouchDrag && sr.WorkspaceIdx >= 0 && sr.WorkspaceIdx < len(a.state.Workspaces) {
				ws := a.state.Workspaces[sr.WorkspaceIdx]
				if ws != nil && len(ws.Tabs) > 1 && sr.TabIdx >= 0 && sr.TabIdx < len(ws.Tabs) {
					a.drag = mouseDragState{
						kind:     dragSpaceTabReorder,
						wsID:     ws.ID,
						tabID:    ws.Tabs[sr.TabIdx].ID,
						startCol: x,
						startRow: y,
						lastCol:  x,
						lastRow:  y,
					}
				}
			}
			return
		}
		a.state.SwitchWorkspace(sr.WorkspaceIdx)
		a.state.SelectedWorkspace = sr.WorkspaceIdx
		a.state.SelectedSpaceTab = -1
		a.ensureSelectedSpaceRowVisible()
		if a.geom.MobileInboxOpen {
			a.returnFocusToTerminal()
			a.state.MobileInboxOpen = false
		} else {
			focusSidebar(0)
		}
		a.recomputeAndSync(ctx)
		if !a.geom.IsMobile && !skipTouchDrag && len(a.state.Workspaces) > 1 && sr.WorkspaceIdx >= 0 && sr.WorkspaceIdx < len(a.state.Workspaces) {
			if ws := a.state.Workspaces[sr.WorkspaceIdx]; ws != nil {
				a.drag = mouseDragState{
					kind:        dragSpaceWorkspaceReorder,
					wsID:        ws.ID,
					dragMachine: sr.Machine,
					dragPinned:  sr.IsPinned,
					startCol:    x,
					startRow:    y,
					lastCol:     x,
					lastRow:     y,
				}
			}
		}
		return
	}

	// 5. Lower sidebar HERD rows: trailing ⋮ menu, [✉ N] inbox badge, ★/☆ pin toggle, or row tap to focus agent.
	for _, hit := range a.geom.SidebarAgentMenuRects {
		if hit.Rect.Contains(x, y) && hit.Index >= 0 && hit.Index < len(a.geom.SidebarLowerRows) {
			row := a.geom.SidebarLowerRows[hit.Index]
			if row.Kind == state.SidebarRowEntry && row.Entry.TerminalAddr != "" {
				a.state.SelectAgentRow(a.geom.SidebarLowerRows, hit.Index)
				a.openAgentRowActionsModal(row.Entry)
				a.anchorModalDesktop(hit.Rect.X+hit.Rect.W/2, hit.Rect.Y)
				a.modalMouseDown = true
				return
			}
		}
	}
	for _, hit := range a.geom.SidebarAgentInboxRects {
		if hit.Rect.Contains(x, y) && hit.Addr != "" {
			a.openInboxModal(hit.Addr, false)
			a.modalMouseDown = true
			return
		}
	}
	for _, hit := range a.geom.SidebarAgentPinRects {
		if hit.Rect.Contains(x, y) && hit.Index >= 0 && hit.Index < len(a.geom.SidebarLowerRows) {
			row := a.geom.SidebarLowerRows[hit.Index]
			if row.Kind == state.SidebarRowEntry && row.Entry.TerminalAddr != "" {
				a.state.SelectAgentRow(a.geom.SidebarLowerRows, hit.Index)
				focusSidebar(1)
				a.togglePinTerminal(row.Entry.TerminalAddr)
				a.recomputeAndSync(ctx)
				return
			}
		}
	}
	for _, hit := range a.geom.SidebarVisibleRows {
		if hit.Rect.Contains(x, y) && hit.Index >= 0 && hit.Index < len(a.geom.SidebarLowerRows) {
			row := a.geom.SidebarLowerRows[hit.Index]
			a.state.SelectAgentRow(a.geom.SidebarLowerRows, hit.Index)
			if row.Kind == state.SidebarRowGroupHeader {
				focusSidebar(1)
				a.state.ToggleSidebarGroupCollapse(row.GroupKey)
				a.recomputeAndSync(ctx)
				return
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
			if a.geom.MobileInboxOpen {
				a.returnFocusToTerminal()
				a.state.MobileInboxOpen = false
			} else {
				focusSidebar(1)
			}
			a.recomputeAndSync(ctx)
			return
		}
	}

	// 5b. Catch-all click anywhere else inside Spaces (SPACES/HERD headers or empty body): focus that section!
	if !a.geom.SidebarRect.Empty() && a.geom.SidebarRect.Contains(x, y) {
		wasNav := a.state.IsSidebarFocused()
		switch {
		case a.geom.SidebarAgentRect.Contains(x, y) || a.geom.SidebarAgentHeaderRect.Contains(x, y):
			focusSidebar(1)
		case ui.EffectiveSidebarPanelMode(a.state, a.geom.IsMobile) == "tabbed":
			focusSidebar(a.state.SidebarActiveTab)
		default:
			focusSidebar(0)
		}
		if !wasNav {
			a.recomputeAndSync(ctx)
		}
		return
	}

	// 5c. Status-bar unread notification banner -> open Agent Board modal.
	if !a.geom.StatusNotifRect.Empty() && a.geom.StatusNotifRect.Contains(x, y) {
		a.openBoardModal()
		a.modalMouseDown = true
		return
	}
	// 5d. Status-bar update indicator (`ship 0.1.2 ↑0.1.3` or mobile `↑`) -> open Update Available modal.
	if !a.geom.StatusUpdateRect.Empty() && a.geom.StatusUpdateRect.Contains(x, y) {
		a.openUpdateModal()
		a.modalMouseDown = true
		return
	}
	// 5e. Status-bar `SHIP` quick-menu pill beside `KEYS` (desktop) -> toggle Ship menu modal.
	if !a.geom.StatusShipRect.Empty() && a.geom.StatusShipRect.Contains(x, y) {
		a.openShipMenuModal()
		a.modalMouseDown = true
		return
	}
	// 5f. Status-bar `KEYS` button beside SHIP -> toggle Help / Keybindings modal.
	if !a.geom.StatusKeysRect.Empty() && a.geom.StatusKeysRect.Contains(x, y) {
		a.executeBinding(ctx, config.Binding{Action: config.ActionHelp})
		a.modalMouseDown = true
		return
	}
	// 5g. Status-bar `[✉ N]` queued-messages pill -> toggle Queued Messages Inbox modal.
	if !a.geom.StatusInboxRect.Empty() && a.geom.StatusInboxRect.Contains(x, y) {
		a.openInboxModal("", true)
		a.modalMouseDown = true
		return
	}

	// 6. Tab bar machine pill, mobile controls ([«][‹][tab][›][+][»]), overflow scroll buttons & tab hits.
	tabY := y
	if !a.geom.IsMobile && y == 0 && a.geom.TabBarRect.Y == 1 && x >= a.geom.TabBarRect.X && x < a.geom.TabBarRect.X+a.geom.TabBarRect.W {
		tabY = 1
	}
	// Mobile [«] 3-step cycle: Herd -> Spaces -> collapse back to Ship.
	if !a.geom.TabLeftDrawerRect.Empty() && a.geom.TabLeftDrawerRect.Contains(x, tabY) {
		switch {
		case !a.state.MobileInboxOpen:
			a.handleMobileNavButton(ctx, "nav:herd")
		case a.state.SidebarActiveTab == 1:
			a.handleMobileNavButton(ctx, "nav:spaces")
		default:
			a.handleMobileNavButton(ctx, "nav:ship")
		}
		return
	}
	// Mobile [»] 3-step cycle: Files -> Changes -> collapse back to Ship.
	if !a.geom.TabRightDrawerRect.Empty() && a.geom.TabRightDrawerRect.Contains(x, tabY) {
		switch {
		case !a.state.Drawer.Open:
			a.handleMobileNavButton(ctx, "nav:files")
		case a.state.Drawer.Tab == int(ui.DrawerTabFiles):
			a.handleMobileNavButton(ctx, "nav:changes")
		default:
			a.handleMobileNavButton(ctx, "nav:ship")
		}
		return
	}
	if !a.geom.TabPrevRect.Empty() && a.geom.TabPrevRect.Contains(x, tabY) {
		if ws := a.state.CurrentWorkspace(); ws != nil && ws.ActiveTab > 0 {
			a.returnFocusToTerminal()
			a.state.MobileInboxOpen = false
			if a.geom.IsMobile {
				a.state.Drawer.Open = false
				a.state.Drawer.ShowDetail = false
			}
			a.state.SwitchTab(ws.ActiveTab - 1)
			a.recomputeAndSync(ctx)
		}
		return
	}
	if !a.geom.TabNextRect.Empty() && a.geom.TabNextRect.Contains(x, tabY) {
		if ws := a.state.CurrentWorkspace(); ws != nil && ws.ActiveTab+1 < len(ws.Tabs) {
			a.returnFocusToTerminal()
			a.state.MobileInboxOpen = false
			if a.geom.IsMobile {
				a.state.Drawer.Open = false
				a.state.Drawer.ShowDetail = false
			}
			a.state.SwitchTab(ws.ActiveTab + 1)
			a.recomputeAndSync(ctx)
		}
		return
	}
	if !a.geom.TabMachineRect.Empty() && a.geom.TabMachineRect.Contains(x, tabY) {
		a.executeBinding(ctx, config.Binding{Action: config.ActionOpenMachines})
		a.modalMouseDown = true
		return
	}
	if !a.geom.TabScrollLeftRect.Empty() && a.geom.TabScrollLeftRect.Contains(x, tabY) {
		if ws := a.state.CurrentWorkspace(); ws != nil && ws.TabScroll > 0 {
			ws.TabScroll--
			ws.TabScrollManual = true
			a.recomputeAndSync(ctx)
		}
		return
	}
	if !a.geom.TabScrollRightRect.Empty() && a.geom.TabScrollRightRect.Contains(x, tabY) {
		if ws := a.state.CurrentWorkspace(); ws != nil && a.geom.TabHasRight && ws.TabScroll+1 < len(ws.Tabs) {
			ws.TabScroll++
			ws.TabScrollManual = true
			a.recomputeAndSync(ctx)
		}
		return
	}
	if !a.geom.TabMenuRect.Empty() && a.geom.TabMenuRect.Contains(x, tabY) {
		a.openTabListModal()
		a.anchorModalDesktop(a.geom.TabMenuRect.X+a.geom.TabMenuRect.W-2, a.geom.TabMenuRect.Y)
		a.modalMouseDown = true
		return
	}
	for _, hit := range a.geom.TabHits {
		if hit.Rect.Contains(x, tabY) {
			if a.geom.IsMobile {
				a.openTabListModal()
				a.modalMouseDown = true
				return
			}
			a.returnFocusToTerminal()
			a.state.MobileInboxOpen = false
			a.state.SwitchTab(hit.TabIdx)
			a.recomputeAndSync(ctx)
			if !skipTouchDrag {
				if ws := a.state.CurrentWorkspace(); ws != nil && len(ws.Tabs) > 1 && hit.TabIdx >= 0 && hit.TabIdx < len(ws.Tabs) {
					a.drag = mouseDragState{
						kind:     dragTabReorder,
						wsID:     ws.ID,
						tabID:    ws.Tabs[hit.TabIdx].ID,
						startCol: x,
						startRow: y,
						lastCol:  x,
						lastRow:  y,
					}
				}
			}
			return
		}
	}
	if a.geom.NewTabRect.Contains(x, tabY) {
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		if a.geom.IsMobile {
			a.state.Drawer.Open = false
			a.state.Drawer.ShowDetail = false
		}
		a.openLauncher(ctx)
		a.modalMouseDown = true
		return
	}
	if !a.geom.TabZoomRect.Empty() && a.geom.TabZoomRect.Contains(x, tabY) {
		a.toggleZenMode(ctx)
		return
	}

	// When the full-screen mobile Inbox drawer is open, never click through into underlying panes.
	if a.geom.MobileInboxOpen {
		return
	}

	// 6a. Files & Changes drawer clicks (resize border, tabs, buttons, list rows, detail lines).
	if a.handleDrawerMouse(ctx, x, y, !skipTouchDrag) {
		return
	}

	// Clicking outside Spaces and Code returns keyboard focus to panes while leaving desktop panels docked.
	if a.state.FocusedDockPane != 0 {
		a.state.ClearDockFocus()
		a.recomputeAndSync(ctx)
	}

	// 6b. Clickable [1/N] / [‹ 1/N ›] pane-cycle badge in pane header (mobile auto-zoom or desktop zoom).
	if !a.geom.PaneCycleRect.Empty() && a.geom.PaneCycleRect.Contains(x, y) {
		if tab := a.state.CurrentTab(); tab != nil && tab.Layout != nil {
			if a.geom.IsMobile && a.geom.PaneCycleRect.W >= 7 && x < a.geom.PaneCycleRect.X+a.geom.PaneCycleRect.W/2 {
				tab.Layout.CyclePrev()
			} else {
				tab.Layout.CycleNext()
			}
			a.state.MarkFocusedSeen()
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
		}
		return
	}

	// 7. Unified split divider drag across tab BSP splits and outer pinned dock boundaries.
	for _, sb := range a.geom.SplitBorders {
		hit := (sb.Dir == layout.SplitVertical && x == sb.Pos && y >= sb.Area.Y && y < sb.Area.Y+sb.Area.H) ||
			(sb.Dir == layout.SplitHorizontal && y == sb.Pos && x >= sb.Area.X && x < sb.Area.X+sb.Area.W)
		if !hit {
			continue
		}
		switch sb.Source {
		case "dock:sidebar":
			if sb.Dir == layout.SplitVertical {
				prevW := a.state.SidebarWidth
				if prevW < sidebarMinWidth {
					prevW = 30
				}
				a.drag = mouseDragState{kind: dragSidebarWidth, preCollapseSize: prevW}
			} else {
				prevH := a.state.SidebarHeight
				if prevH < sidebarMinHeight {
					prevH = 10
				}
				a.drag = mouseDragState{kind: dragSidebarHeight, preCollapseSize: prevH}
			}
		case "dock:drawer":
			if sb.Dir == layout.SplitVertical {
				prevW := a.state.Drawer.Width
				if prevW < drawerMinWidth {
					prevW = 44
				}
				a.drag = mouseDragState{kind: dragDrawerWidth, preCollapseSize: prevW}
			} else {
				prevH := a.state.Drawer.Height
				if prevH < drawerMinHeight {
					prevH = 14
				}
				a.drag = mouseDragState{kind: dragDrawerHeight, preCollapseSize: prevH}
			}
		case "dock:sidebar-split":
			a.drag = mouseDragState{kind: dragSidebarDivider}
		case "dock:drawer-split":
			a.drag = mouseDragState{kind: dragDrawerDivider}
		default:
			a.drag = mouseDragState{
				kind:      dragSplitBorder,
				splitPath: sb.Path,
				splitDir:  sb.Dir,
				splitArea: sb.Area,
			}
		}
		return
	}

	// 7a. Click/tap a pane's `[✉ N]` queued-message badge -> open ModalInbox filtered on that pane.
	for _, hit := range a.geom.PaneInboxHits {
		if hit.Rect.Contains(x, y) && hit.TerminalAddr != "" {
			a.openInboxModal(hit.TerminalAddr, false)
			a.modalMouseDown = true
			return
		}
	}

	// 7b. Click/tap focused pane's title / '▾' arrow -> open Pane List / Menu modal near '▾'.
	for _, hit := range a.geom.PaneActionHits {
		if hit.Rect.Contains(x, y) {
			a.handlePaneActionClick(ctx, hit)
			return
		}
	}

	// 7c. Click a mini-tab inside a stacked pane header -> switch Active member & focus it.
	for _, hit := range a.geom.StackTabHits {
		if hit.Rect.Contains(x, y) {
			if tab := a.state.CurrentTab(); tab != nil && tab.Layout != nil && tab.Layout.Contains(hit.PaneID) {
				a.returnFocusToTerminal()
				tab.Layout.SetFocus(hit.PaneID)
				a.state.MarkFocusedSeen()
				a.state.StateDirty = true
				a.recomputeAndSync(ctx)
			}
			return
		}
	}

	for _, hit := range a.geom.PaneHeaderHits {
		if hit.Rect.Contains(x, y) {
			a.openPaneListModal(hit.PaneID)
			a.anchorModalDesktop(hit.ArrowX, hit.Rect.Y)
			a.modalMouseDown = true
			return
		}
	}

	// 8. Click inside a pane -> focus, Ctrl/Alt+Click link open, or single/double/triple-click selection.
	for _, pr := range a.geom.Panes {
		if pr.Rect.Contains(x, y) {
			if state.IsDockPaneID(pr.ID) {
				a.state.FocusDockPane(pr.ID)
				a.recomputeAndSync(ctx)
				return
			}
			if tab := a.state.CurrentTab(); tab != nil {
				if tab.Layout.SetFocus(pr.ID) {
					a.state.MarkFocusedSeen()
					a.state.StateDirty = true
					a.recomputeAndSync(ctx)
				}
				if pane := tab.Panes[pr.ID]; pane != nil && pane.IsWidget() {
					if pr.Inner.Contains(x, y) {
						a.handleWidgetPaneMouse(ctx, pane, x, y, tcell.Button1, mods)
					}
					return
				}
			}
			if pr.Inner.Contains(x, y) {
				if pvt := a.PaneVT(pr.ID); pvt != nil {
					absRow := pvt.ViewportTopAbsRow() + (y - pr.Inner.Y)
					col := x - pr.Inner.X

					// Ctrl+Click or Alt+Click opens OSC 8 hyperlinks, URLs, or file:line references.
					if mods&(tcell.ModCtrl|tcell.ModAlt) != 0 {
						if link, ok := pvt.LinkAt(absRow, col); ok {
							a.lastClickCount = 0
							if !skipTouchDrag {
								a.mouseCapSwallow = true
							}
							a.openDetectedLink(ctx, pr.ID, link, false)
							return
						}
					}

					now := time.Now()
					colDiff := col - a.lastClickCol
					if colDiff < 0 {
						colDiff = -colDiff
					}
					clickCount := 1
					if a.lastClickPane == pr.ID && a.lastClickRow == absRow && colDiff <= 1 && now.Sub(a.lastClickAt) <= 450*time.Millisecond {
						clickCount = (a.lastClickCount % 3) + 1
					}
					a.lastClickAt = now
					a.lastClickPane = pr.ID
					a.lastClickRow = absRow
					a.lastClickCol = col
					a.lastClickCount = clickCount

					switch clickCount {
					case 2:
						if sc, ec, ok := pvt.WordBoundsAt(absRow, col); ok {
							pvt.SetSelection(absRow, sc, absRow, ec)
							a.drag = mouseDragState{
								kind:         dragPaneSelect,
								paneID:       pr.ID,
								paneInner:    pr.Inner,
								startRow:     absRow,
								startCol:     sc,
								selectMode:   selectWord,
								wordStartCol: sc,
								wordEndCol:   ec,
								moved:        true,
							}
							return
						}
					case 3:
						if sc, ec, ok := pvt.LineBoundsAt(absRow); ok {
							pvt.SetSelection(absRow, sc, absRow, ec)
							a.drag = mouseDragState{
								kind:       dragPaneSelect,
								paneID:     pr.ID,
								paneInner:  pr.Inner,
								startRow:   absRow,
								startCol:   sc,
								selectMode: selectLine,
								moved:      true,
							}
							return
						}
					}

					pvt.ClearSelection()
					a.drag = mouseDragState{
						kind:       dragPaneSelect,
						paneID:     pr.ID,
						paneInner:  pr.Inner,
						startRow:   absRow,
						startCol:   col,
						selectMode: selectChar,
					}
				}
			}
			return
		}
	}
}

const (
	sidebarMinWidth       = 14
	sidebarCollapseWidth  = 9 // 5-col hysteresis past minimum width 14
	sidebarMinHeight      = 6
	sidebarCollapseHeight = 3 // 3-row hysteresis past minimum height 6
	drawerMinWidth        = 28
	drawerCollapseWidth   = 20 // 8-col hysteresis past minimum width 28
	drawerMinHeight       = 6
	drawerCollapseHeight  = 3 // 3-row hysteresis past minimum height 6
)

func (a *App) updateMouseDrag(ctx context.Context, x, y int) {
	switch a.drag.kind {
	case dragSidebarWidth:
		w, _ := a.screen.Size()
		var nw int
		if a.geom.SidebarDock == ui.DockRight {
			nw = w - x
		} else {
			nw = x + 1
		}
		if nw <= sidebarCollapseWidth {
			restore := a.drag.preCollapseSize
			if restore < sidebarMinWidth {
				restore = 30
			}
			a.state.SidebarWidth = restore
			a.cfg.SidebarWidth = restore
			a.clearPanelZoom()
			a.state.SidebarVisible = false
			a.cfg.SidebarVisible = false
			if a.state.IsSidebarFocused() {
				a.state.ClearDockFocus()
			}
			a.state.StateDirty = true
			a.drag = mouseDragState{kind: dragCancelled}
			a.recomputeAndSync(ctx)
			a.state.SetToast("Spaces & Herd collapsed", false, 1500*time.Millisecond)
			return
		}
		if nw < sidebarMinWidth {
			nw = sidebarMinWidth
		}
		if nw > w/2 {
			nw = w / 2
		}
		if nw != a.state.SidebarWidth {
			a.state.SidebarWidth = nw
			a.cfg.SidebarWidth = nw
			a.state.StateDirty = true
			a.recomputeLayoutGeometry()
			a.scheduleDebouncedResize()
		}
	case dragSidebarHeight:
		_, h := a.screen.Size()
		bodyH := h
		if a.state.StatusBarVisible && h >= 2 {
			bodyH = h - 1
		}
		var nh int
		if a.geom.SidebarDock == ui.DockBottom {
			nh = bodyH - y
		} else {
			nh = y + 1
		}
		if nh <= sidebarCollapseHeight {
			restore := a.drag.preCollapseSize
			if restore < sidebarMinHeight {
				restore = 10
			}
			a.state.SidebarHeight = restore
			a.cfg.SidebarHeight = restore
			a.clearPanelZoom()
			a.state.SidebarVisible = false
			a.cfg.SidebarVisible = false
			if a.state.IsSidebarFocused() {
				a.state.ClearDockFocus()
			}
			a.state.StateDirty = true
			a.drag = mouseDragState{kind: dragCancelled}
			a.recomputeAndSync(ctx)
			a.state.SetToast("Spaces & Herd collapsed", false, 1500*time.Millisecond)
			return
		}
		if nh < sidebarMinHeight {
			nh = sidebarMinHeight
		}
		if nh > bodyH/2 {
			nh = bodyH / 2
		}
		if nh != a.state.SidebarHeight {
			a.state.SidebarHeight = nh
			a.cfg.SidebarHeight = nh
			a.recomputeLayoutGeometry()
			a.scheduleDebouncedResize()
		}
	case dragSidebarDivider:
		if a.geom.SidebarDividerVertical {
			w := a.geom.SidebarRect.W
			if w > 10 {
				ratio := float64(x-a.geom.SidebarRect.X) / float64(w)
				if ratio < 0.2 {
					ratio = 0.2
				}
				if ratio > 0.8 {
					ratio = 0.8
				}
				a.state.SidebarSplitRatio = ratio
				a.cfg.SidebarSplitRatio = ratio
				a.state.StateDirty = true
				a.recomputeAndSync(ctx)
			}
		} else {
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
				a.cfg.SidebarSplitRatio = ratio
				a.state.StateDirty = true
				a.recomputeAndSync(ctx)
			}
		}
	case dragDrawerWidth:
		w, _ := a.screen.Size()
		var nw int
		if a.geom.DrawerDock == ui.DockLeft {
			nw = x + 1
		} else {
			nw = w - x
		}
		if nw <= drawerCollapseWidth {
			restore := a.drag.preCollapseSize
			if restore < drawerMinWidth {
				restore = 44
			}
			a.state.Drawer.Width = restore
			a.cfg.DrawerWidth = restore
			a.drag = mouseDragState{kind: dragCancelled}
			a.closeDrawer(ctx)
			a.state.SetToast("Files & Changes collapsed", false, 1500*time.Millisecond)
			return
		}
		if nw < drawerMinWidth {
			nw = drawerMinWidth
		}
		maxW := w - 24
		if maxW > 120 {
			maxW = 120
		}
		if nw > maxW {
			nw = maxW
		}
		if nw >= drawerMinWidth && nw != a.state.Drawer.Width {
			a.state.Drawer.Width = nw
			a.cfg.DrawerWidth = nw
			a.recomputeLayoutGeometry()
			a.scheduleDebouncedResize()
		}
	case dragDrawerHeight:
		_, h := a.screen.Size()
		bodyH := h
		if a.state.StatusBarVisible && h >= 2 {
			bodyH = h - 1
		}
		var nh int
		if a.geom.DrawerDock == ui.DockTop {
			nh = y + 1
		} else {
			nh = bodyH - y
		}
		if nh <= drawerCollapseHeight {
			restore := a.drag.preCollapseSize
			if restore < drawerMinHeight {
				restore = 14
			}
			a.state.Drawer.Height = restore
			a.cfg.DrawerHeight = restore
			a.drag = mouseDragState{kind: dragCancelled}
			a.closeDrawer(ctx)
			a.state.SetToast("Files & Changes collapsed", false, 1500*time.Millisecond)
			return
		}
		if nh < drawerMinHeight {
			nh = drawerMinHeight
		}
		if nh > bodyH/2 {
			nh = bodyH / 2
		}
		if nh != a.state.Drawer.Height {
			a.state.Drawer.Height = nh
			a.cfg.DrawerHeight = nh
			a.recomputeLayoutGeometry()
			a.scheduleDebouncedResize()
		}
	case dragDrawerDivider:
		dr := a.geom.Drawer.Rect
		if a.geom.Drawer.DividerVertical {
			if dr.W > 10 {
				ratio := float64(x-dr.X) / float64(dr.W)
				if ratio < 0.2 {
					ratio = 0.2
				}
				if ratio > 0.8 {
					ratio = 0.8
				}
				a.state.Drawer.SplitRatio = ratio
				a.cfg.DrawerSplitRatio = ratio
				a.recomputeAndSync(ctx)
			}
		} else if dr.H > 6 {
			ratio := float64(y-dr.Y) / float64(dr.H)
			if ratio < 0.2 {
				ratio = 0.2
			}
			if ratio > 0.8 {
				ratio = 0.8
			}
			a.state.Drawer.SplitRatio = ratio
			a.cfg.DrawerSplitRatio = ratio
			a.recomputeAndSync(ctx)
		}
	case dragDrawerHScroll:
		a.scrubDrawerPreviewHorizontal(x)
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
			a.recomputeLayoutGeometry()
			a.scheduleDebouncedResize()
		}
	case dragMobileTouchScroll:
		if dy := a.drag.lastRow - y; dy != 0 {
			a.drag.moved = true
			a.drag.lastRow = y
			switch a.drag.touchTarget {
			case "spaces":
				a.scrollSidebarSpacesBy(dy)
			case "herd":
				a.scrollSidebarHerdBy(dy)
			case "files", "changes", "detail":
				a.scrollDrawerAt(a.drag.startCol, a.drag.startRow, dy, dy)
			}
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
		switch a.drag.selectMode {
		case selectWord:
			a.drag.moved = true
			wsc, wec, ok := pvt.WordBoundsAt(absRow, col)
			if !ok {
				wsc, wec = col, col
			}
			if absRow < a.drag.startRow || (absRow == a.drag.startRow && wsc < a.drag.wordStartCol) {
				pvt.SetSelection(absRow, wsc, a.drag.startRow, a.drag.wordEndCol)
			} else {
				pvt.SetSelection(a.drag.startRow, a.drag.wordStartCol, absRow, wec)
			}
		case selectLine:
			a.drag.moved = true
			r0, r1 := a.drag.startRow, absRow
			if r0 > r1 {
				r0, r1 = r1, r0
			}
			_, endCol, ok := pvt.LineBoundsAt(r1)
			if !ok {
				endCol = a.drag.paneInner.W - 1
			}
			pvt.SetSelection(r0, 0, r1, endCol)
		default:
			if absRow != a.drag.startRow || col != a.drag.startCol {
				a.drag.moved = true
				pvt.SetSelection(a.drag.startRow, a.drag.startCol, absRow, col)
			}
		}
	case dragTabReorder:
		a.updateTabReorderDrag(ctx, x)
	case dragSpaceWorkspaceReorder:
		a.updateSpaceWorkspaceReorderDrag(ctx, y)
	case dragSpaceTabReorder:
		a.updateSpaceTabReorderDrag(ctx, y)
	}
}

func (a *App) resolveDraggedWorkspace() (int, *state.Workspace) {
	if a.drag.wsID == "" {
		return -1, nil
	}
	for i, ws := range a.state.Workspaces {
		if ws != nil && ws.ID == a.drag.wsID {
			return i, ws
		}
	}
	return -1, nil
}

func resolveDraggedTab(ws *state.Workspace, tabID string) int {
	if ws == nil || tabID == "" {
		return -1
	}
	for i, tab := range ws.Tabs {
		if tab != nil && tab.ID == tabID {
			return i
		}
	}
	return -1
}

func (a *App) cancelReorderDrag(ctx context.Context) {
	moved := a.drag.moved
	// Keep dragCancelled active until Button1 release so subsequent motion events
	// in the same gesture are swallowed instead of re-entering handlePrimaryClick.
	a.drag = mouseDragState{kind: dragCancelled}
	if moved {
		a.recomputeAndSync(ctx)
		a.syncWhereLabels()
	}
}

func (a *App) updateTabReorderDrag(ctx context.Context, x int) {
	wsIdx, ws := a.resolveDraggedWorkspace()
	if ws == nil || wsIdx != a.state.ActiveWorkspace || len(ws.Tabs) <= 1 {
		a.cancelReorderDrag(ctx)
		return
	}
	curTabIdx := resolveDraggedTab(ws, a.drag.tabID)
	if curTabIdx < 0 {
		a.cancelReorderDrag(ctx)
		return
	}
	if len(a.geom.TabHits) == 0 {
		a.drag.lastCol = x
		return
	}
	if !a.geom.TabScrollLeftRect.Empty() && x >= a.geom.TabScrollLeftRect.X && x < a.geom.TabScrollLeftRect.X+a.geom.TabScrollLeftRect.W &&
		x < a.drag.lastCol && a.geom.TabHasLeft && ws.TabScroll > 0 {
		ws.TabScroll--
		ws.TabScrollManual = true
		a.recomputeLayoutGeometry()
	} else if !a.geom.TabScrollRightRect.Empty() && x >= a.geom.TabScrollRightRect.X && x < a.geom.TabScrollRightRect.X+a.geom.TabScrollRightRect.W &&
		x > a.drag.lastCol && a.geom.TabHasRight && ws.TabScroll+1 < len(ws.Tabs) {
		ws.TabScroll++
		ws.TabScrollManual = true
		a.recomputeLayoutGeometry()
	}
	if len(a.geom.TabHits) == 0 {
		a.drag.lastCol = x
		return
	}
	targetIdx := -1
	for _, hit := range a.geom.TabHits {
		if x >= hit.Rect.X && x < hit.Rect.X+hit.Rect.W {
			mid := hit.Rect.X + hit.Rect.W/2
			if hit.TabIdx > curTabIdx && x >= mid {
				targetIdx = hit.TabIdx
			} else if hit.TabIdx < curTabIdx && x <= mid {
				targetIdx = hit.TabIdx
			}
			break
		}
	}
	if targetIdx < 0 {
		first := a.geom.TabHits[0]
		last := a.geom.TabHits[len(a.geom.TabHits)-1]
		if x < first.Rect.X && first.TabIdx < curTabIdx {
			targetIdx = first.TabIdx
		} else if x >= last.Rect.X+last.Rect.W && last.TabIdx > curTabIdx {
			targetIdx = last.TabIdx
		}
	}
	if targetIdx >= 0 && targetIdx != curTabIdx {
		if a.state.MoveTabInWorkspace(wsIdx, curTabIdx, targetIdx) {
			a.drag.moved = true
			a.recomputeLayoutGeometry()
		}
	}
	a.drag.lastCol = x
}

func (a *App) autoScrollSpacesForDrag(y int) {
	wsRect := a.geom.SidebarWSRect
	if wsRect.Empty() {
		return
	}
	listTop := wsRect.Y + ui.SidebarWSHeaderRows(wsRect.H)
	listBot := wsRect.Y + wsRect.H - ui.SidebarWSBottomPad(wsRect.H)
	if y < listTop && y < a.drag.lastRow && a.geom.SidebarWSHasAbove {
		a.scrollSidebarSpacesBy(-1)
		a.recomputeLayoutGeometry()
	} else if y >= listBot && y > a.drag.lastRow && a.geom.SidebarWSHasBelow {
		a.scrollSidebarSpacesBy(1)
		a.recomputeLayoutGeometry()
	}
}

func (a *App) updateSpaceWorkspaceReorderDrag(ctx context.Context, y int) {
	curWSIdx, ws := a.resolveDraggedWorkspace()
	if ws == nil || len(a.state.Workspaces) <= 1 {
		a.cancelReorderDrag(ctx)
		return
	}
	a.autoScrollSpacesForDrag(y)
	type wsBlock struct {
		wsIdx         int
		topY          int
		botY          int
		firstRowEndY  int
		lastRowStartY int
	}
	var blocks []wsBlock
	byWS := make(map[int]int, len(a.state.Workspaces))
	// Only consider target workspaces in the same pinned/machine group so dragging stays clean.
	for _, hit := range a.geom.SidebarSpaceVisibleRows {
		if hit.Index < 0 || hit.Index >= len(a.geom.SidebarSpaceRows) {
			continue
		}
		sr := a.geom.SidebarSpaceRows[hit.Index]
		if sr.IsHeader() || sr.WorkspaceIdx < 0 || sr.IsPinned != a.drag.dragPinned {
			continue
		}
		if !a.drag.dragPinned && sr.Machine != a.drag.dragMachine {
			continue
		}
		rowTop := hit.Rect.Y
		rowBot := hit.Rect.Y + hit.Rect.H - 1
		if bi, ok := byWS[sr.WorkspaceIdx]; ok {
			b := &blocks[bi]
			if rowTop < b.topY {
				b.topY = rowTop
				b.firstRowEndY = rowBot
			}
			if rowBot > b.botY {
				b.botY = rowBot
				b.lastRowStartY = rowTop
			}
		} else {
			byWS[sr.WorkspaceIdx] = len(blocks)
			blocks = append(blocks, wsBlock{
				wsIdx:         sr.WorkspaceIdx,
				topY:          rowTop,
				botY:          rowBot,
				firstRowEndY:  rowBot,
				lastRowStartY: rowTop,
			})
		}
	}
	if len(blocks) == 0 {
		a.drag.lastRow = y
		return
	}
	curBlockIdx := -1
	for bi, b := range blocks {
		if b.wsIdx == curWSIdx {
			curBlockIdx = bi
			break
		}
	}
	targetWS := -1
	for bi, b := range blocks {
		if y >= b.topY && y <= b.botY {
			if (curBlockIdx >= 0 && bi > curBlockIdx || curBlockIdx < 0 && b.wsIdx > curWSIdx) && y >= b.lastRowStartY {
				targetWS = b.wsIdx
			} else if (curBlockIdx >= 0 && bi < curBlockIdx || curBlockIdx < 0 && b.wsIdx < curWSIdx) && y <= b.firstRowEndY {
				targetWS = b.wsIdx
			}
			break
		}
	}
	if targetWS < 0 {
		first := blocks[0]
		last := blocks[len(blocks)-1]
		if y < first.topY && (curBlockIdx > 0 || (curBlockIdx < 0 && first.wsIdx < curWSIdx)) {
			targetWS = first.wsIdx
		} else if y > last.botY && ((curBlockIdx >= 0 && curBlockIdx < len(blocks)-1) || (curBlockIdx < 0 && last.wsIdx > curWSIdx)) {
			targetWS = last.wsIdx
		}
	}
	if targetWS >= 0 && targetWS != curWSIdx {
		moved := false
		// When dragging an unpinned clustered parent checkout, move its clustered worktrees with it.
		if !a.drag.dragPinned && a.state.SpacesGroupWorktrees {
			isWT, cd := a.state.WorkspaceWorktreeMeta(ws)
			if !isWT && cd != "" {
				// Only drag the primary main checkout (matching appendClustered) together with
				// its unpinned linked worktrees; extra non-worktree spaces stay standalone.
				primaryMainIdx := -1
				var clusterBlock []int
				for i, cand := range a.state.Workspaces {
					if cand == nil || cand.Pinned || cand.Machine != ws.Machine {
						continue
					}
					cIsWT, ccd := a.state.WorkspaceWorktreeMeta(cand)
					if ccd != cd {
						continue
					}
					if !cIsWT {
						if primaryMainIdx < 0 {
							primaryMainIdx = i
							clusterBlock = append(clusterBlock, i)
						}
					} else {
						clusterBlock = append(clusterBlock, i)
					}
				}
				if primaryMainIdx == curWSIdx && len(clusterBlock) >= 2 {
					moved = a.state.MoveWorkspaceBlockTo(clusterBlock, targetWS)
				}
			}
		}
		if !moved {
			moved = a.state.MoveWorkspaceTo(curWSIdx, targetWS)
		}
		if moved {
			a.drag.moved = true
			a.ensureSelectedSpaceRowVisible()
			a.recomputeLayoutGeometry()
		}
	}
	a.drag.lastRow = y
}

func (a *App) updateSpaceTabReorderDrag(ctx context.Context, y int) {
	wsIdx, ws := a.resolveDraggedWorkspace()
	if ws == nil || len(ws.Tabs) <= 1 {
		a.cancelReorderDrag(ctx)
		return
	}
	curTabIdx := resolveDraggedTab(ws, a.drag.tabID)
	if curTabIdx < 0 {
		a.cancelReorderDrag(ctx)
		return
	}
	a.autoScrollSpacesForDrag(y)
	firstTab, lastTab := -1, -1
	firstTopY, lastBotY := 0, 0
	targetTab := -1
	for _, hit := range a.geom.SidebarSpaceVisibleRows {
		if hit.Index < 0 || hit.Index >= len(a.geom.SidebarSpaceRows) {
			continue
		}
		sr := a.geom.SidebarSpaceRows[hit.Index]
		if sr.Kind != state.SidebarSpaceRowTab || sr.WorkspaceIdx != wsIdx {
			continue
		}
		rowTop := hit.Rect.Y
		rowBot := hit.Rect.Y + hit.Rect.H - 1
		if firstTab < 0 {
			firstTab = sr.TabIdx
			firstTopY = rowTop
		}
		lastTab = sr.TabIdx
		lastBotY = rowBot
		if y >= rowTop && y <= rowBot {
			targetTab = sr.TabIdx
		}
	}
	if targetTab < 0 && firstTab >= 0 {
		if y < firstTopY && firstTab < curTabIdx {
			targetTab = firstTab
		} else if y > lastBotY && lastTab > curTabIdx {
			targetTab = lastTab
		}
	}
	if targetTab >= 0 && targetTab != curTabIdx {
		if a.state.MoveTabInWorkspace(wsIdx, curTabIdx, targetTab) {
			a.drag.moved = true
			a.ensureSelectedSpaceRowVisible()
			a.recomputeLayoutGeometry()
		}
	}
	a.drag.lastRow = y
}

func (a *App) finishMouseDrag(ctx context.Context) {
	kind := a.drag.kind
	moved := a.drag.moved
	if kind == dragMobileTouchScroll {
		sx, sy := a.drag.startCol, a.drag.startRow
		a.drag = mouseDragState{}
		if !moved {
			a.handlePrimaryClick(ctx, sx, sy, 0, true)
		}
		return
	}
	if kind == dragPaneSelect && moved {
		if pvt := a.PaneVT(a.drag.paneID); pvt != nil {
			if active, r0, c0, r1, c1 := pvt.SelectionBounds(); active {
				text := pvt.ExtractSelection(r0, c0, r1, c1, false)
				if text != "" {
					a.state.SetToast(fmt.Sprintf("Copied %d chars", len(text)), false, 2*time.Second)
					go func(payload string) {
						if err := ui.CopyToClipboard(payload); err != nil {
							a.post(func() {
								a.state.SetToast(fmt.Sprintf("Copied %d chars (OSC 52)", len(payload)), false, 2*time.Second)
								a.markDirty()
							})
						}
					}(text)
				}
			}
		}
	}
	a.drag = mouseDragState{}
	switch kind {
	case dragSidebarWidth, dragSidebarHeight, dragDrawerWidth, dragDrawerHeight, dragSplitBorder:
		a.recomputeAndSync(ctx)
	case dragTabReorder, dragSpaceWorkspaceReorder, dragSpaceTabReorder:
		if moved {
			a.recomputeAndSync(ctx)
			a.syncWhereLabels()
		}
	}
}

func (a *App) scrollSidebarSpacesBy(delta int) {
	rowStep := ui.EffectiveListRowStep(a.cfg, a.geom.IsMobile)
	wsH := a.geom.SidebarWSRect.H - ui.SidebarWSHeaderRows(a.geom.SidebarWSRect.H) - ui.SidebarWSBottomPad(a.geom.SidebarWSRect.H)
	rows := a.geom.SidebarSpaceRows
	if len(rows) == 0 {
		rows = a.state.SidebarSpaceRows()
	}
	maxScroll := ui.SidebarSpaceMaxScroll(rows, wsH, rowStep)
	prevScroll := a.state.SidebarWSScroll
	a.state.SidebarWSScroll += delta
	if a.state.SidebarWSScroll < 0 {
		a.state.SidebarWSScroll = 0
	}
	if a.state.SidebarWSScroll > maxScroll {
		a.state.SidebarWSScroll = maxScroll
	}
	if a.state.SidebarWSScroll != prevScroll {
		a.recomputeLayoutGeometry()
		a.maybeRefreshActiveGitContext(false)
	}
}

func (a *App) scrollSidebarHerdBy(delta int) {
	rowStep := ui.EffectiveListRowStep(a.cfg, a.geom.IsMobile)
	agH := a.geom.SidebarAgentRect.H - ui.SidebarAgentTopPad(a.geom.SidebarAgentRect.H) - ui.SidebarAgentBottomPad(a.geom.SidebarAgentRect.H)
	maxScroll := ui.SidebarLowerMaxScroll(a.geom.SidebarLowerRows, agH, rowStep)
	a.state.SidebarAgentScroll += delta
	if a.state.SidebarAgentScroll < 0 {
		a.state.SidebarAgentScroll = 0
	}
	if a.state.SidebarAgentScroll > maxScroll {
		a.state.SidebarAgentScroll = maxScroll
	}
}

func (a *App) handleMouseWheel(x, y int, up bool, mods tcell.ModMask) bool {
	rowStep := ui.EffectiveListRowStep(a.cfg, a.geom.IsMobile)
	wheelStep := 3
	if rowStep > 1 {
		wheelStep = 2
	}
	delta := wheelStep
	if up {
		delta = -wheelStep
	}

	// 1. Sidebar Workspaces section scroll.
	if !a.geom.SidebarWSRect.Empty() && a.geom.SidebarWSRect.Contains(x, y) {
		a.scrollSidebarSpacesBy(delta)
		return true
	}

	// 2. Sidebar Agents / Terminals section scroll.
	if !a.geom.SidebarAgentRect.Empty() && a.geom.SidebarAgentRect.Contains(x, y) {
		a.scrollSidebarHerdBy(delta)
		return true
	}

	// 2b. Fallback anywhere inside SidebarRect (e.g. mobile header/padding zone).
	if !a.geom.SidebarRect.Empty() && a.geom.SidebarRect.Contains(x, y) {
		if a.state.SidebarActiveTab == 1 && ui.EffectiveSidebarPanelMode(a.state, a.geom.IsMobile) == "tabbed" {
			a.scrollSidebarHerdBy(delta)
		} else {
			a.scrollSidebarSpacesBy(delta)
		}
		return true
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
		return true
	}

	if a.geom.MobileInboxOpen {
		return false
	}

	if a.handleDrawerWheel(x, y, up) {
		return true
	}

	if a.tryForwardPaneMouseWheel(x, y, up, false, mods) {
		return false
	}

	for _, pr := range a.geom.Panes {
		if state.IsDockPaneID(pr.ID) || !pr.Inner.Contains(x, y) {
			continue
		}
		if tab := a.state.CurrentTab(); tab != nil {
			if pane := tab.Panes[pr.ID]; pane != nil && pane.IsWidget() {
				return a.handleWidgetPaneWheel(pane, x, y, up)
			}
		}
		pvt := a.PaneVT(pr.ID)
		if pvt == nil {
			return false
		}
		if up {
			pvt.ScrollBy(3)
		} else {
			pvt.ScrollBy(-3)
		}
		return true
	}
	return false
}

func (a *App) scrollModalBy(m *state.ModalState, delta int) {
	if m == nil || delta == 0 {
		return
	}
	vis := len(a.geom.Modal.Rows)
	if vis < 1 {
		vis = 1
	}
	if m.Kind == state.ModalHelp {
		lines, entries := ui.BuildHelpDisplay(a.keymap, m.Query)
		if len(entries) == 0 {
			return
		}
		helpVis := a.geom.Modal.ListH
		if helpVis < 1 {
			helpVis = vis
		}
		maxScroll := len(lines) - helpVis
		if maxScroll < 0 {
			maxScroll = 0
		}
		m.Scroll += delta
		if m.Scroll < 0 {
			m.Scroll = 0
		}
		if m.Scroll > maxScroll {
			m.Scroll = maxScroll
		}
		// Keep Selected on a visible entry inside the new scroll window so render doesn't snap back.
		firstEntry, lastEntry := -1, -1
		for i := m.Scroll; i < len(lines) && i < m.Scroll+helpVis; i++ {
			if !lines[i].Header {
				if firstEntry < 0 {
					firstEntry = lines[i].EntryIndex
				}
				lastEntry = lines[i].EntryIndex
			}
		}
		if firstEntry >= 0 {
			if m.Selected < firstEntry {
				m.Selected = firstEntry
			} else if m.Selected > lastEntry {
				m.Selected = lastEntry
			}
		}
		return
	}

	count := 0
	if m.Kind == state.ModalBoard {
		cols, _ := a.state.BuildBoardColumns(time.Now(), m.BoardShowShelved, m.BoardShowAll)
		col := m.BoardCol
		if col < 0 || col > 3 {
			return
		}
		entries := cols[col].Entries
		n := len(entries)
		if n <= 0 {
			m.BoardSel[col] = 0
			m.BoardSelAddr[col] = ""
			return
		}
		a.syncBoardColumnAnchor(m, cols, col)
		sel := m.BoardSel[col] + delta
		if sel < 0 {
			sel = 0
		}
		if sel >= n {
			sel = n - 1
		}
		m.BoardSel[col] = sel
		m.BoardSelAddr[col] = entries[sel].TerminalAddr
		return
	}
	switch m.Kind {
	case state.ModalNavigator:
		count = len(a.state.BuildNavigatorItems(m.Query))
	case state.ModalSettings:
		count = len(ui.FilterSettingsRows(a.cfg, m.Query))
	case state.ModalMachines:
		count = 1 + len(a.state.Machines)
	case state.ModalWorktrees:
		count = len(m.Worktrees)
	case state.ModalLauncher:
		count = len(m.LauncherItems)
	case state.ModalPalette:
		count = len(m.PaletteItems)
	case state.ModalPaneTransfer:
		count = len(a.state.BuildPaneTransferItems(m.Extra, m.Query))
	case state.ModalShipMenu:
		count = len(ui.BuildShipMenuItemsForViewport(a.state, a.geom.IsMobile))
	case state.ModalRowActions:
		count = len(ui.BuildRowActionItems(m))
	case state.ModalTabList:
		if ws := a.state.CurrentWorkspace(); ws != nil {
			count = len(ws.Tabs)
		}
	case state.ModalPaneList:
		if tab := a.state.CurrentTab(); tab != nil && tab.Layout != nil {
			count = tab.Layout.PaneCount()
		}
	case state.ModalNewWorkspace:
		count = len(m.DirEntries)
	case state.ModalPicker:
		count = len(ui.FilterPickerItems(m.PickerItems, m.Query))
	case state.ModalReport:
		a.scrollReportPreview(m, delta)
		return
	case state.ModalInbox:
		a.scrollInboxModal(m, delta)
		return
	}
	if count <= 0 {
		return
	}
	maxIdx := count - 1
	maxScroll := count - vis
	if maxScroll < 0 {
		maxScroll = 0
	}
	// Advance viewport scroll immediately on the very first wheel/touch flick,
	// and keep Selected inside the new visible window so Render never snaps Scroll back.
	m.Scroll += delta
	if m.Scroll < 0 {
		m.Scroll = 0
	}
	if m.Scroll > maxScroll {
		m.Scroll = maxScroll
	}
	m.Selected += delta
	if m.Selected < m.Scroll {
		m.Selected = m.Scroll
	}
	visMax := m.Scroll + vis - 1
	if visMax > maxIdx {
		visMax = maxIdx
	}
	if m.Selected > visMax {
		m.Selected = visMax
	}
	if m.Selected < 0 {
		m.Selected = 0
	}
	if m.Selected > maxIdx {
		m.Selected = maxIdx
	}
}

func (a *App) handleModalMouse(ctx context.Context, ev *tcell.EventMouse) {
	m := a.state.Modal
	if m == nil || m.Kind == state.ModalNone {
		a.resetModalDrag()
		return
	}
	if a.modalDragActive && a.modalDragModal != m {
		a.resetModalDrag()
	}
	x, y := ev.Position()
	btn := ev.Buttons()

	// Mouse wheel scrolls list modals immediately without leaking to underlying panes.
	if btn&tcell.WheelUp != 0 || btn&tcell.WheelDown != 0 {
		step := 3
		if a.geom.IsMobile {
			step = 2
			if len(a.geom.Modal.Rows) <= 4 {
				step = 1
			}
		}
		if btn&tcell.WheelUp != 0 {
			step = -step
		}
		a.scrollModalBy(m, step)
		return
	}

	anyBtn := btn & (tcell.Button1 | tcell.Button2 | tcell.Button3)
	if anyBtn == 0 {
		a.modalMouseDown = false
		if a.modalDragActive {
			moved := a.modalDragMoved
			hitIdx := a.modalDragHitIdx
			hitAddr := a.modalDragHitAddr
			a.resetModalDrag()
			if !moved && hitIdx >= 0 {
				a.activateModalRow(ctx, m, hitIdx, hitAddr)
			}
		}
		return
	}
	// Ongoing mobile touch-drag inside modal list: scroll vertically on drag motion.
	if a.modalDragActive {
		if dy := a.modalDragLastY - y; dy != 0 {
			a.modalDragMoved = true
			a.modalDragLastY = y
			a.scrollModalBy(m, dy)
		}
		return
	}
	if a.modalMouseDown {
		return
	}
	a.modalMouseDown = true

	mg := a.geom.Modal
	// Backdrop click outside modal box (any mouse button) cancels key capture or dismisses modal.
	if !mg.Box.Empty() && !mg.Box.Contains(x, y) {
		if m.Kind == state.ModalHelp && m.CaptureKey {
			m.CaptureKey = false
			m.PendingSpec = ""
			m.ConflictSummary = ""
			return
		}
		wasBoard := m.Kind == state.ModalBoard
		if m.PromptID != 0 {
			a.resolveCLIPrompt(m.PromptID, cliPromptResult{Cancelled: true})
		}
		a.state.Modal = nil
		if wasBoard {
			a.scheduleSnoozeWake()
		}
		return
	}

	// Only primary button activates controls inside the modal box.
	if btn&tcell.Button1 == 0 {
		return
	}

	// 1. Check clickable buttons/chips first.
	for _, b := range mg.Buttons {
		if !b.Rect.Contains(x, y) {
			continue
		}
		switch b.ID {
		case "close":
			wasBoard := m.Kind == state.ModalBoard
			if m.PromptID != 0 {
				a.resolveCLIPrompt(m.PromptID, cliPromptResult{Cancelled: true})
			}
			a.state.Modal = nil
			if wasBoard {
				a.scheduleSnoozeWake()
			}
		case "cancel":
			if m.Kind == state.ModalHelp && m.CaptureKey {
				m.CaptureKey = false
				m.PendingSpec = ""
				m.ConflictSummary = ""
			} else if m.Kind == state.ModalConfirm {
				a.confirmModalAction(ctx, m, false)
			} else {
				if m.PromptID != 0 {
					a.resolveCLIPrompt(m.PromptID, cliPromptResult{Cancelled: true})
				}
				a.state.Modal = nil
			}
		case "confirm":
			a.confirmModalAction(ctx, m, true)
		case "ok":
			a.confirmInputModal(ctx, m)
		case "target:tab", "target:split-v", "target:split-h":
			m.LaunchTarget = strings.TrimPrefix(b.ID, "target:")
		case "prompt":
			if m.LauncherMode == state.LauncherTask {
				m.LauncherMode = state.LauncherFilter
			} else {
				a.enterLauncherPromptMode(m)
			}
		case "model":
			if m.LauncherMode == state.LauncherModel {
				m.LauncherMode = state.LauncherFilter
				m.ModelInput = ""
			} else {
				a.openLauncherModelPicker(m)
			}
		case "model:default":
			a.applyLauncherModel(m, "")
		case "model:apply":
			a.applyLauncherModel(m, m.ModelInput)
		case "model:cancel":
			m.LauncherMode = state.LauncherFilter
			m.ModelInput = ""
		case "squad:add":
			a.addSelectedToSquad(m)
		case "squad:pop":
			a.popSquadPane(m)
		case "squad:save":
			a.promptSaveSquadRecipe(m)
		case "squad:launch":
			a.launchLauncherSelected(ctx, m, "")
		case "open":
			a.openSelectedMachine(ctx, m)
		case "add":
			a.machineAddPrompt()
		case "reconnect":
			a.machineReconnectSelected(m)
		case "remove":
			a.machineRemoveSelected(m)
		case "rebind":
			a.startKeybindCapture(m)
		case "reset":
			a.resetSelectedKeybind(m)
		case "save":
			a.saveKeybindsToConfig(m)
		case "toggle_direct":
			if m.CaptureField != "prefix" {
				m.CaptureDirect = !m.CaptureDirect
			}
		case "override":
			if m.PendingSpec != "" {
				a.applyCapturedKeybind(m, m.PendingSpec, true)
			}
		case "pane:split_dir":
			a.togglePaneTransferSplitDir(m)
		case "update:run", "update:copy", "update:notes", "update:skip", "update:later", "update:recheck":
			a.handleUpdateModalAction(ctx, b.ID)
		case "core:refresh":
			a.refreshCoreHealth(m)
		case "core:copy_linger":
			a.copyCoreLingerCmd(m)
		case "nw:up":
			a.newWorkspaceGoParent(m)
		case "nw:home":
			a.newWorkspaceGoHome(m)
		case "nw:hidden":
			m.DirShowHidden = !m.DirShowHidden
			a.refreshNewWorkspaceModal(m, false)
		case "nw:create":
			a.confirmNewWorkspaceModal(ctx, m, true)
		case "wt:open", "wt:new", "wt:remove", "wt:prune", "wt:refresh", "wt:layout_sibling", "wt:layout_dedicated", "wt:create", "wt:cancel":
			a.handleWorktreesModalAction(ctx, m, b.ID)
		case "wt:field_branch":
			m.WorktreeFocusField = 0
		case "wt:field_base":
			m.WorktreeFocusField = 1
		case "tab:switch", "tab:new", "tab:rename", "tab:close":
			a.handleTabListModalAction(ctx, m, b.ID)
		case "pane:focus", "pane:inbox", "pane:resume", "pane:clear_resume", "pane:split_v", "pane:split_h", "pane:stack_new", "pane:stack_neighbor", "pane:unstack", "pane:stack_prev", "pane:stack_next", "pane:zoom", "pane:keep", "pane:rename", "pane:break", "pane:widget_hidden", "pane:widget_wrap", "pane:widget_refresh", "pane:widget_group", "pane:widget_sort", "pane:widget_attn", "pane:widget_worktrees", "pane:close":
			a.handlePaneListModalAction(ctx, m, b.ID)
		case "board:search", "board:shelved", "board:all", "board:focus", "board:resume", "board:yes", "board:no", "board:reply", "board:interrupt", "board:pin", "board:settle", "board:snooze":
			a.handleBoardModalAction(ctx, m, b.ID)
		default:
			if strings.HasPrefix(b.ID, "report:") {
				a.handleReportModalAction(ctx, m, b.ID)
			} else if strings.HasPrefix(b.ID, "inbox:") {
				a.handleInboxModalAction(ctx, m, b.ID)
			} else if strings.HasPrefix(b.ID, "board:col:") {
				a.handleBoardModalAction(ctx, m, b.ID)
			} else if strings.HasPrefix(b.ID, "model:preset:") {
				if idx, err := strconv.Atoi(strings.TrimPrefix(b.ID, "model:preset:")); err == nil {
					if it, ok := a.launcherSelectedItem(m); ok {
						presets := a.modelsForLauncherItem(it)
						if idx >= 0 && idx < len(presets) {
							a.applyLauncherModel(m, presets[idx])
						}
					}
				}
			}
		}
		return
	}

	// 2. Check clickable list rows. On mobile, defer tap activation to release so vertical
	// finger-drag scrolls the list instead of activating the row under the touch point.
	for _, hit := range mg.Rows {
		if !hit.Rect.Contains(x, y) {
			continue
		}
		if a.geom.IsMobile {
			a.modalDragActive = true
			a.modalDragModal = m
			a.modalDragLastY = y
			a.modalDragMoved = false
			a.modalDragHitIdx = hit.Index
			a.modalDragHitAddr = hit.Addr
			return
		}
		a.activateModalRow(ctx, m, hit.Index, hit.Addr)
		return
	}
	// Touch-drag anywhere inside the modal body on mobile still scrolls the list.
	if a.geom.IsMobile && len(mg.Rows) > 0 && mg.Box.Contains(x, y) {
		a.modalDragActive = true
		a.modalDragModal = m
		a.modalDragLastY = y
		a.modalDragMoved = false
		a.modalDragHitIdx = -1
		a.modalDragHitAddr = ""
	}
}

func (a *App) activateModalRow(ctx context.Context, m *state.ModalState, rowIdx int, rowAddr string) {
	if m == nil {
		return
	}
	switch m.Kind {
	case state.ModalNavigator:
		m.Selected = rowIdx
		a.confirmNavigatorSelection(ctx, m)
	case state.ModalPaneTransfer:
		m.Selected = rowIdx
		a.confirmPaneTransferSelection(ctx, m)
	case state.ModalPalette:
		m.Selected = rowIdx
		a.confirmPaletteSelection(ctx, m)
	case state.ModalLauncher:
		m.Selected = rowIdx
		if m.LauncherMode == state.LauncherModel {
			a.openLauncherModelPicker(m)
		} else if len(m.SquadPanes) == 0 {
			a.launchLauncherSelected(ctx, m, "")
		}
	case state.ModalSettings:
		m.Selected = rowIdx
		a.adjustSettingRow(ctx, m, +1)
	case state.ModalReport:
		if m.Report != nil && m.Report.PickingAgent {
			m.Report.AgentSelected = rowIdx
			a.launchSelectedTroubleshootAgent(ctx, m, rowIdx)
		}
	case state.ModalInbox:
		if m.Inbox != nil && rowIdx >= 0 && rowIdx < len(m.Inbox.Items) {
			if m.Inbox.Selected != rowIdx {
				m.Inbox.Selected = rowIdx
				m.Inbox.PreviewScroll = 0
			}
		}
	case state.ModalMachines:
		if m.Selected == rowIdx {
			a.openSelectedMachine(ctx, m)
		} else {
			m.Selected = rowIdx
		}
	case state.ModalWorktrees:
		if m.Selected == rowIdx {
			a.openSelectedWorktree(ctx, m)
		} else {
			m.Selected = rowIdx
		}
	case state.ModalHelp:
		if m.CaptureKey {
			return
		}
		if m.Selected == rowIdx {
			a.startKeybindCapture(m)
		} else {
			m.Selected = rowIdx
		}
	case state.ModalShipMenu:
		m.Selected = rowIdx
		a.executeShipMenuItem(ctx, rowIdx)
	case state.ModalRowActions:
		m.Selected = rowIdx
		a.executeRowAction(ctx, m, rowIdx)
	case state.ModalTabList:
		m.Selected = rowIdx
		a.handleTabListModalAction(ctx, m, "tab:switch")
	case state.ModalPaneList:
		m.Selected = rowIdx
		a.handlePaneListModalAction(ctx, m, "pane:focus")
	case state.ModalBoard:
		a.handleBoardCardClick(ctx, m, rowIdx, rowAddr)
	case state.ModalPicker:
		matches := ui.FilterPickerItems(m.PickerItems, m.Query)
		if rowIdx >= 0 && rowIdx < len(matches) {
			sel := matches[rowIdx]
			a.state.Modal = nil
			a.resolveCLIPrompt(m.PromptID, cliPromptResult{OK: true, Value: sel.Label, Index: sel.OrigIndex})
		}
	case state.ModalNewWorkspace:
		if rowIdx >= 0 && rowIdx < len(m.DirEntries) {
			m.Selected = rowIdx
			sel := m.DirEntries[rowIdx]
			switch sel.Kind {
			case "current", "create":
				a.confirmNewWorkspaceModal(ctx, m, false)
			case "parent", "dir":
				a.newWorkspaceDrillInto(m, sel.Path)
			}
		}
	}
}
