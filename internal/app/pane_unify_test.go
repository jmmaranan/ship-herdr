package app

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

func toastMsg(a *App) string {
	if a.state.Toast == nil {
		return ""
	}
	return a.state.Toast.Message
}

func sendPrefixKey(a *App, ctx context.Context, key tcell.Key, r rune, mod tcell.ModMask) {
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
	a.handleKey(ctx, tcell.NewEventKey(key, r, mod))
}

func clickModalBtn(t *testing.T, a *App, ctx context.Context, id string) {
	t.Helper()
	for _, b := range a.geom.Modal.Buttons {
		if b.ID == id {
			a.handleMouse(ctx, tcell.NewEventMouse(b.Rect.X+b.Rect.W/2, b.Rect.Y, tcell.Button1, tcell.ModNone))
			a.handleMouse(ctx, tcell.NewEventMouse(b.Rect.X+b.Rect.W/2, b.Rect.Y, tcell.ButtonNone, tcell.ModNone))
			return
		}
	}
	t.Fatalf("modal button %q not found in %+v", id, a.geom.Modal.Buttons)
}

func TestPrefixDockCloseResizeSwapAndStackCycle(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 140, 40)
	a.cfg.ConfirmClose = true
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/repo"}
	tab := a.state.CurrentTab()
	p1 := tab.Layout.Focus
	tab.Panes[p1].TerminalAddr = "t1"
	a.state.RecordLastTerminalFocused()
	a.state.SidebarVisible = true
	a.state.SidebarWidth = 28
	a.state.SidebarPanelMode = "split"
	a.state.SidebarSplitRatio = 0.50
	a.state.Drawer.Open = true
	a.state.Drawer.Width = 36
	a.state.Drawer.PanelMode = "tabbed"
	a.state.Drawer.Tab = int(ui.DrawerTabFiles)
	a.renderNow()

	// 1. prefix+x on outer sidebar hides sidebar without closing background terminal t1.
	a.state.FocusDockPane(state.DockSpacesPaneID)
	sendPrefixKey(a, ctx, tcell.KeyRune, 'x', tcell.ModNone)
	if a.state.SidebarVisible || a.cfg.SidebarVisible {
		t.Fatalf("expected prefix+x on sidebar to hide it, state=%v cfg=%v", a.state.SidebarVisible, a.cfg.SidebarVisible)
	}
	if a.state.Modal != nil {
		t.Fatalf("expected no confirm modal when hiding sidebar, got %+v", a.state.Modal)
	}
	if _, ok := tab.Panes[p1]; !ok || a.state.FocusedDockPane != 0 {
		t.Fatalf("expected background terminal p1 preserved and refocused, panes=%v dock=%v", len(tab.Panes), a.state.FocusedDockPane)
	}

	// 2. prefix+x on outer drawer hides drawer without killing t1.
	a.state.Drawer.Open = true
	a.state.FocusDockPane(state.DockFilesPaneID)
	a.renderNow()
	sendPrefixKey(a, ctx, tcell.KeyRune, 'x', tcell.ModNone)
	if a.state.Drawer.Open {
		t.Fatalf("expected prefix+x on drawer to hide it")
	}
	if _, ok := tab.Panes[p1]; !ok || a.state.FocusedDockPane != 0 {
		t.Fatalf("expected background terminal p1 preserved after hiding drawer")
	}

	// 3. Re-open docks; prefix+r resizes left sidebar in screen-space and preserves FocusedDockPane on Esc/Enter/q.
	a.state.SidebarVisible = true
	a.state.Drawer.Open = true
	a.state.FocusDockPane(state.DockSpacesPaneID)
	a.renderNow()
	startW := a.state.SidebarWidth
	sendPrefixKey(a, ctx, tcell.KeyRune, 'r', tcell.ModNone)
	if a.state.Mode != state.ModeResize || a.state.FocusedDockPane != state.DockSpacesPaneID {
		t.Fatalf("expected ModeResize preserving DockSpacesPaneID, mode=%v dock=%v", a.state.Mode, a.state.FocusedDockPane)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'l', tcell.ModNone))
	if a.state.SidebarWidth != startW+4 || a.cfg.SidebarWidth != startW+4 {
		t.Fatalf("expected sidebar width +4 (%d), got state=%d cfg=%d", startW+4, a.state.SidebarWidth, a.cfg.SidebarWidth)
	}
	// Down arrow adjusts SidebarSplitRatio in split mode.
	startRatio := a.state.SidebarSplitRatio
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone))
	if a.state.SidebarSplitRatio <= startRatio {
		t.Fatalf("expected split ratio to increase from %.2f, got %.2f", startRatio, a.state.SidebarSplitRatio)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.Mode != state.ModeNormal || a.state.FocusedDockPane != state.DockSpacesPaneID {
		t.Fatalf("expected Esc from ModeResize to keep DockSpacesPaneID, mode=%v dock=%v", a.state.Mode, a.state.FocusedDockPane)
	}

	// Resizing right drawer left grows drawer width.
	a.state.FocusDockPane(state.DockFilesPaneID)
	a.renderNow()
	startDW := a.state.Drawer.Width
	sendPrefixKey(a, ctx, tcell.KeyRune, 'r', tcell.ModNone)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'h', tcell.ModNone))
	if a.state.Drawer.Width != startDW+4 {
		t.Fatalf("expected right drawer width +4 (%d), got %d", startDW+4, a.state.Drawer.Width)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'q', tcell.ModNone))
	if a.state.Mode != state.ModeNormal || a.state.FocusedDockPane != state.DockFilesPaneID {
		t.Fatalf("expected q from ModeResize to keep DockFilesPaneID, mode=%v dock=%v", a.state.Mode, a.state.FocusedDockPane)
	}

	// Vertical orientation honors up/down height and ignores left/right for height (keeps dock focus).
	a.state.PanelOrientation = "vertical"
	a.state.SidebarHeight = 12
	a.state.FocusDockPane(state.DockSpacesPaneID)
	a.renderNow()
	sendPrefixKey(a, ctx, tcell.KeyRune, 'r', tcell.ModNone)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'j', tcell.ModNone))
	if a.state.SidebarHeight != 14 {
		t.Fatalf("expected vertical sidebar height 14, got %d", a.state.SidebarHeight)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if a.state.FocusedDockPane != state.DockSpacesPaneID {
		t.Fatalf("expected Enter from ModeResize to keep DockSpacesPaneID")
	}

	// 4. prefix+shift+h/j/k/l swaps panels on axis and no-ops off axis while preserving FocusedDockPane.
	a.state.PanelOrientation = "horizontal"
	a.state.PanelSwapped = false
	a.state.FocusDockPane(state.DockSpacesPaneID)
	a.renderNow()
	sendPrefixKey(a, ctx, tcell.KeyRune, 'J', tcell.ModShift)
	if a.state.PanelSwapped || a.state.FocusedDockPane != state.DockSpacesPaneID {
		t.Fatalf("expected off-axis swap to no-op and keep dock focus, swapped=%v dock=%v", a.state.PanelSwapped, a.state.FocusedDockPane)
	}
	sendPrefixKey(a, ctx, tcell.KeyRune, 'L', tcell.ModShift)
	if !a.state.PanelSwapped || a.state.FocusedDockPane != state.DockSpacesPaneID {
		t.Fatalf("expected on-axis swap to flip PanelSwapped and keep dock focus, swapped=%v dock=%v", a.state.PanelSwapped, a.state.FocusedDockPane)
	}
	// Reset swap for clarity.
	sendPrefixKey(a, ctx, tcell.KeyRune, 'H', tcell.ModShift)
	if a.state.PanelSwapped || a.state.FocusedDockPane != state.DockSpacesPaneID {
		t.Fatalf("expected reverse swap back to false, swapped=%v dock=%v", a.state.PanelSwapped, a.state.FocusedDockPane)
	}

	// 5. prefix+], prefix+}, prefix+{ cycle outer docks and BSP stacks (and toast when unstacked).
	a.state.FocusDockPane(state.DockSpacesPaneID)
	sendPrefixKey(a, ctx, tcell.KeyRune, ']', tcell.ModNone)
	if a.state.FocusedDockPane != state.DockHerdPaneID || a.state.SidebarActiveTab != 1 {
		t.Fatalf("expected prefix+] on Spaces -> Herd, dock=%v tab=%d", a.state.FocusedDockPane, a.state.SidebarActiveTab)
	}
	sendPrefixKey(a, ctx, tcell.KeyRune, '{', tcell.ModNone)
	if a.state.FocusedDockPane != state.DockSpacesPaneID || a.state.SidebarActiveTab != 0 {
		t.Fatalf("expected prefix+{ on Herd -> Spaces, dock=%v tab=%d", a.state.FocusedDockPane, a.state.SidebarActiveTab)
	}
	a.state.FocusDockPane(state.DockFilesPaneID)
	sendPrefixKey(a, ctx, tcell.KeyRune, '}', tcell.ModNone)
	if a.state.FocusedDockPane != state.DockChangesPaneID || a.state.Drawer.Tab != int(ui.DrawerTabChanges) {
		t.Fatalf("expected prefix+} on Files -> Changes, dock=%v tab=%d", a.state.FocusedDockPane, a.state.Drawer.Tab)
	}

	// Back to unstacked terminal -> toast.
	a.returnFocusToTerminal()
	sendPrefixKey(a, ctx, tcell.KeyRune, ']', tcell.ModNone)
	if !strings.Contains(toastMsg(a), "not stacked") {
		t.Fatalf("expected unstacked toast, got %q", toastMsg(a))
	}

	// Stack p1 + t2 -> prefix+] / prefix+{ cycle.
	p2 := a.state.StackNewPaneWithFocus(0, 0, p1, "t2", false).ID
	tab.Layout.SetFocus(p1)
	a.renderNow()
	sendPrefixKey(a, ctx, tcell.KeyRune, ']', tcell.ModNone)
	if tab.Layout.Focus != p2 {
		t.Fatalf("expected prefix+] to cycle stack to p2 (%v), got %v", p2, tab.Layout.Focus)
	}
	sendPrefixKey(a, ctx, tcell.KeyRune, '{', tcell.ModNone)
	if tab.Layout.Focus != p1 {
		t.Fatalf("expected prefix+{ to cycle stack back to p1 (%v), got %v", p1, tab.Layout.Focus)
	}
}

func TestPrefixGuardsOnDocksAndWidgets(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 36)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	tab := a.state.CurrentTab()
	p1 := tab.Layout.Focus
	tab.Panes[p1].TerminalAddr = "t1"
	a.state.RecordLastTerminalFocused()
	a.state.SidebarVisible = true
	a.renderNow()

	// Terminal-only guards on outer dock keep dock focus and toast.
	for _, tc := range []struct {
		key tcell.Key
		r   rune
		mod tcell.ModMask
	}{
		{tcell.KeyRune, '[', tcell.ModNone},
		{tcell.KeyRune, '/', tcell.ModNone},
		{tcell.KeyRune, 'e', tcell.ModNone},
		{tcell.KeyRune, 'V', tcell.ModShift},
		{tcell.KeyCtrlK, 0, tcell.ModCtrl},
	} {
		a.state.Toast = nil
		a.state.FocusDockPane(state.DockSpacesPaneID)
		sendPrefixKey(a, ctx, tc.key, tc.r, tc.mod)
		if a.state.FocusedDockPane != state.DockSpacesPaneID {
			t.Errorf("terminal-only guard %v/%q lost dock focus: %v", tc.key, tc.r, a.state.FocusedDockPane)
		}
		if toastMsg(a) != "Action requires a terminal pane" {
			t.Errorf("terminal-only guard %v/%q toast = %q", tc.key, tc.r, toastMsg(a))
		}
	}

	// Tab-pane-only guards on outer dock keep dock focus and toast.
	for _, tc := range []struct {
		r   rune
		mod tcell.ModMask
	}{
		{'!', tcell.ModNone},
		{'M', tcell.ModShift},
		{'E', tcell.ModShift},
	} {
		a.state.Toast = nil
		a.state.FocusDockPane(state.DockSpacesPaneID)
		sendPrefixKey(a, ctx, tcell.KeyRune, tc.r, tc.mod)
		if a.state.FocusedDockPane != state.DockSpacesPaneID {
			t.Errorf("tab-only guard %q lost dock focus: %v", tc.r, a.state.FocusedDockPane)
		}
		if toastMsg(a) != "Focus a tab pane first" {
			t.Errorf("tab-only guard %q toast = %q", tc.r, toastMsg(a))
		}
	}

	// prefix+shift+p on SPACES toasts "Cannot rename a widget pane", while on HERD opens rename agent modal.
	a.state.Toast = nil
	a.state.Modal = nil
	a.state.FocusDockPane(state.DockSpacesPaneID)
	a.state.NavigateSection = 0
	sendPrefixKey(a, ctx, tcell.KeyRune, 'P', tcell.ModShift)
	if a.state.FocusedDockPane != state.DockSpacesPaneID || toastMsg(a) != "Cannot rename a widget pane" {
		t.Fatalf("expected rename guard on SPACES, dock=%v toast=%q", a.state.FocusedDockPane, toastMsg(a))
	}
	a.state.Toast = nil
	a.state.FocusDockPane(state.DockHerdPaneID)
	a.state.NavigateSection = 1
	a.state.SelectedAgentRow = 0
	a.renderNow()
	sendPrefixKey(a, ctx, tcell.KeyRune, 'P', tcell.ModShift)
	// Should either open rename modal (if agent entry selected) or at least NOT show "Cannot rename a widget pane".
	if toastMsg(a) == "Cannot rename a widget pane" {
		t.Fatalf("expected HERD rename agent path to bypass widget guard")
	}
	a.state.Modal = nil
	a.returnFocusToTerminal()
}

func TestWidgetPaneDirectKeysAndMenuParity(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 36)
	a.cfg.ConfirmClose = true
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	tab := a.state.CurrentTab()
	pTerm := tab.Layout.Focus
	tab.Panes[pTerm].TerminalAddr = "t1"
	a.state.RecordLastTerminalFocused()
	a.state.SidebarVisible = true
	a.state.SidebarPanelMode = "tabbed"
	a.state.SidebarActiveTab = 0
	a.state.Drawer.Open = true
	a.state.Drawer.PanelMode = "tabbed"
	a.state.Drawer.Tab = int(ui.DrawerTabFiles)

	// Split a tab-tiled WidgetFiles pane next to pTerm.
	pFiles := a.state.SplitWidgetPaneWithFocus(0, 0, pTerm, layout.SplitHorizontal, state.WidgetFiles, false).ID
	a.renderNow()

	// 1. m and v on tab-tiled widget toast without mutating outer Drawer.PanelMode.
	for _, r := range []rune{'m', 'v'} {
		a.state.Toast = nil
		tab.Layout.SetFocus(pFiles)
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
		if a.state.Drawer.PanelMode != "tabbed" {
			t.Fatalf("expected %q on tab widget not to mutate outer Drawer.PanelMode, got %q", r, a.state.Drawer.PanelMode)
		}
		if !strings.Contains(toastMsg(a), "docked sidebars") {
			t.Fatalf("expected %q toast mentioning docked sidebars, got %q", r, toastMsg(a))
		}
	}

	// 2. z on tab-tiled WidgetFiles toggles tab.Zoomed (never PanelZoom).
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	if !tab.Zoomed || a.state.EffectivePanelZoom() != "" {
		t.Fatalf("expected z on tab WidgetFiles to toggle tab.Zoomed only, zoomed=%v panelZoom=%q", tab.Zoomed, a.state.EffectivePanelZoom())
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	if tab.Zoomed {
		t.Fatalf("expected second z to unzoom tab")
	}

	// 3. Tab on unstacked tab-tiled WidgetFiles is a no-op and never flips outer Drawer.Tab.
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone))
	if a.state.Drawer.Tab != int(ui.DrawerTabFiles) {
		t.Fatalf("expected Tab on unstacked tab widget not to flip outer Drawer.Tab, got %d", a.state.Drawer.Tab)
	}
	// Stack a terminal onto pFiles: Tab cycles BSP stack without flipping outer Drawer.Tab.
	pStackedTerm := a.state.StackNewPaneWithFocus(0, 0, pFiles, "t1", false).ID
	tab.Layout.SetFocus(pFiles)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone))
	if tab.Layout.Focus != pStackedTerm || a.state.Drawer.Tab != int(ui.DrawerTabFiles) {
		t.Fatalf("expected Tab on stacked tab widget to cycle stack to %v without flipping Drawer.Tab, focus=%v tab=%d", pStackedTerm, tab.Layout.Focus, a.state.Drawer.Tab)
	}
	tab.Layout.SetFocus(pStackedTerm)
	a.closeFocusedPaneNow(ctx, false)
	tab.Layout.SetFocus(pFiles)
	a.renderNow()

	// 4. Esc peels filter first, then bounces straight to LastTerminalPane (pTerm).
	a.state.Drawer.Focus = int(ui.DrawerFocusFilter)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.Drawer.Focus == int(ui.DrawerFocusFilter) || tab.Layout.Focus != pFiles {
		t.Fatalf("expected first Esc to exit filter while staying on pFiles, focus=%d pane=%v", a.state.Drawer.Focus, tab.Layout.Focus)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if tab.Layout.Focus != pTerm {
		t.Fatalf("expected second Esc to jump back to LastTerminalPane pTerm (%v), got %v", pTerm, tab.Layout.Focus)
	}

	// 5. Outer docks accept BOTH m and v for Split/Tabbed toggle.
	a.state.FocusDockPane(state.DockSpacesPaneID)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'v', tcell.ModNone))
	if a.state.SidebarPanelMode != "split" {
		t.Fatalf("expected 'v' on outer sidebar to toggle mode to split, got %q", a.state.SidebarPanelMode)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'm', tcell.ModNone))
	if a.state.SidebarPanelMode != "tabbed" {
		t.Fatalf("expected 'm' on outer sidebar to toggle mode back to tabbed, got %q", a.state.SidebarPanelMode)
	}

	// 6. Contextual [:] menu on outer left dock accepts 'v' and 'm', swap, orient, close.
	sendPrefixKey(a, ctx, tcell.KeyRune, '.', tcell.ModNone)
	if a.state.Modal == nil || a.state.Modal.RowActionKind != "left_drawer" {
		t.Fatalf("expected left_drawer row actions modal, got %+v", a.state.Modal)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'v', tcell.ModNone))
	if a.state.SidebarPanelMode != "split" {
		t.Fatalf("expected 'v' in left_drawer menu to toggle split, got %q", a.state.SidebarPanelMode)
	}
	sendPrefixKey(a, ctx, tcell.KeyRune, '.', tcell.ModNone)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'b', tcell.ModNone))
	if !a.state.PanelSwapped {
		t.Fatalf("expected 'b' in left_drawer menu to swap panels")
	}
	sendPrefixKey(a, ctx, tcell.KeyRune, '.', tcell.ModNone)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'x', tcell.ModNone))
	if a.state.SidebarVisible {
		t.Fatalf("expected 'x' in left_drawer menu to hide sidebar")
	}

	// 7. ModalPaneList widget chip clicks & hotkeys (Files: hidden/wrap/refresh; Spaces: worktrees clustering toggle).
	a.state.SidebarVisible = true
	a.state.PanelSwapped = false
	tab.Layout.SetFocus(pFiles)
	a.state.Drawer.IncludeHidden = false
	a.renderNow()
	sendPrefixKey(a, ctx, tcell.KeyRune, '.', tcell.ModNone)
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalPaneList {
		t.Fatalf("expected ModalPaneList on tab widget, got %+v", a.state.Modal)
	}
	a.renderNow()
	clickModalBtn(t, a, ctx, "pane:widget_hidden")
	if !a.state.Drawer.IncludeHidden {
		t.Fatalf("expected clicking pane:widget_hidden to toggle IncludeHidden")
	}
	// 'r' on Files in ModalPaneList refreshes (does NOT show rename guard toast).
	a.state.Toast = nil
	sendPrefixKey(a, ctx, tcell.KeyRune, '.', tcell.ModNone)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'r', tcell.ModNone))
	if toastMsg(a) == "Cannot rename a widget pane" || a.state.Modal != nil {
		t.Fatalf("expected 'r' on Files in ModalPaneList to refresh and close modal, modal=%+v toast=%q", a.state.Modal, toastMsg(a))
	}

	// Spaces widget: 'w' chip toggles SpacesGroupWorktrees, 'r' toasts Cannot rename a widget pane.
	pSpaces := a.state.SplitWidgetPaneWithFocus(0, 0, pFiles, layout.SplitHorizontal, state.WidgetSpaces, false).ID
	tab.Layout.SetFocus(pSpaces)
	a.renderNow()
	beforeWT := a.state.SpacesGroupWorktrees
	sendPrefixKey(a, ctx, tcell.KeyRune, '.', tcell.ModNone)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'r', tcell.ModNone))
	if toastMsg(a) != "Cannot rename a widget pane" {
		t.Fatalf("expected 'r' on Spaces in ModalPaneList to toast rename guard, got %q", toastMsg(a))
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'w', tcell.ModNone))
	if a.state.SpacesGroupWorktrees == beforeWT {
		t.Fatalf("expected 'w' on Spaces in ModalPaneList to toggle SpacesGroupWorktrees")
	}

	// 8. q on tab-tiled PaneWidget closes leaf without confirm modal and without hiding outer Sidebar/Drawer.
	tab.Layout.SetFocus(pSpaces)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'q', tcell.ModNone))
	if _, exists := tab.Panes[pSpaces]; exists {
		t.Fatalf("expected q on tab WidgetSpaces to close its leaf")
	}
	if !a.state.SidebarVisible || !a.state.Drawer.Open {
		t.Fatalf("expected q on tab widget not to hide outer docks, sidebar=%v drawer=%v", a.state.SidebarVisible, a.state.Drawer.Open)
	}
	// prefix+x on remaining tab-tiled WidgetFiles closes without confirm modal even with ConfirmClose=true.
	tab.Layout.SetFocus(pFiles)
	sendPrefixKey(a, ctx, tcell.KeyRune, 'x', tcell.ModNone)
	if a.state.Modal != nil {
		t.Fatalf("expected no confirm modal closing WidgetFiles via prefix+x, got %+v", a.state.Modal)
	}
	if _, exists := tab.Panes[pFiles]; exists {
		t.Fatalf("expected prefix+x on tab WidgetFiles to close its leaf")
	}

	// 9. M2: bare z on both tab-tiled WidgetHerd and WidgetBoard stays snooze (never toggles tab.Zoomed);
	//    prefix+z zooms both universally.
	a.state.SplitWidgetPaneWithFocus(0, 0, pTerm, layout.SplitHorizontal, state.WidgetHerd, true)
	a.renderNow()
	tab.Zoomed = false
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	if tab.Zoomed {
		t.Fatalf("expected z on tab WidgetHerd to keep snooze behavior, not toggle tab.Zoomed")
	}
	sendPrefixKey(a, ctx, tcell.KeyRune, 'z', tcell.ModNone)
	if !tab.Zoomed {
		t.Fatalf("expected prefix+z on tab WidgetHerd to zoom tab")
	}
	sendPrefixKey(a, ctx, tcell.KeyRune, 'z', tcell.ModNone)
	a.closeFocusedPaneNow(ctx, false)

	pBoard := a.state.SplitWidgetPaneWithFocus(0, 0, pTerm, layout.SplitHorizontal, state.WidgetBoard, true).ID
	a.renderNow()
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	if tab.Zoomed {
		t.Fatalf("expected bare z on tab WidgetBoard (%v) to keep snooze behavior, not toggle tab.Zoomed", pBoard)
	}
	sendPrefixKey(a, ctx, tcell.KeyRune, 'z', tcell.ModNone)
	if !tab.Zoomed {
		t.Fatalf("expected prefix+z on tab WidgetBoard (%v) to zoom tab", pBoard)
	}
	sendPrefixKey(a, ctx, tcell.KeyRune, 'z', tcell.ModNone)
	a.closeFocusedPaneNow(ctx, false)
}

func TestWidgetSharedDrawerIsolationTextInputSinglePaneCloseAndAllResizeCombos(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 140, 40)
	a.cfg.ConfirmClose = true
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	tab0 := a.state.CurrentTab()
	pTerm := tab0.Layout.Focus
	tab0.Panes[pTerm].TerminalAddr = "t1"
	a.state.RecordLastTerminalFocused()
	a.state.SidebarVisible = true
	a.state.SidebarPanelMode = "tabbed"
	a.state.SidebarActiveTab = 0
	a.state.Drawer.Open = true
	a.state.Drawer.PanelMode = "tabbed"
	a.state.Drawer.Tab = int(ui.DrawerTabFiles)

	// 1. Shared-Drawer cross-talk: tiled WidgetChanges with outer drawer open on FILES.
	pChanges := a.state.SplitWidgetPaneWithFocus(0, 0, pTerm, layout.SplitHorizontal, state.WidgetChanges, true).ID
	a.renderNow()
	for _, ev := range []*tcell.EventKey{
		tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone),
		tcell.NewEventKey(tcell.KeyRune, 'm', tcell.ModNone),
		tcell.NewEventKey(tcell.KeyRune, 'v', tcell.ModNone),
	} {
		a.handleKey(ctx, ev)
		if a.state.Drawer.Tab != int(ui.DrawerTabFiles) || a.state.Drawer.PanelMode != "tabbed" ||
			!a.state.Drawer.Open || a.state.FocusedDockPane != 0 || a.state.SidebarActiveTab != 0 {
			t.Fatalf("shared-Drawer cross-talk after %v: tab=%d mode=%q open=%v dock=%v sbTab=%d",
				ev, a.state.Drawer.Tab, a.state.Drawer.PanelMode, a.state.Drawer.Open, a.state.FocusedDockPane, a.state.SidebarActiveTab)
		}
	}

	// 2. Text-input precedence: typing "qzmv" into tiled WidgetChanges filter lands in Filter without closing/zooming/toggling.
	a.state.Drawer.Focus = int(ui.DrawerFocusFilter)
	a.state.Drawer.Filter = ""
	for _, r := range "qzmv" {
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
	}
	if a.state.Drawer.Filter != "qzmv" || tab0.Zoomed || a.state.Drawer.PanelMode != "tabbed" {
		t.Fatalf("filter text-input precedence failed: filter=%q zoomed=%v mode=%q", a.state.Drawer.Filter, tab0.Zoomed, a.state.Drawer.PanelMode)
	}
	if _, exists := tab0.Panes[pChanges]; !exists {
		t.Fatalf("typing 'q' into filter must not close widget pane")
	}
	a.state.Drawer.Focus = int(ui.DrawerFocusList)
	a.state.Drawer.Filter = ""
	a.closeFocusedPaneNow(ctx, false)

	// Text-input precedence on tiled WidgetBoard search: typing "qzmv" lands in Query.
	pBoard := a.state.SplitWidgetPaneWithFocus(0, 0, pTerm, layout.SplitHorizontal, state.WidgetBoard, true).ID
	a.state.WidgetBoard = &state.BoardWidgetState{SearchActive: true}
	for _, r := range "qzmv" {
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
	}
	if a.state.WidgetBoard.Query != "qzmv" || tab0.Zoomed {
		t.Fatalf("board search text-input precedence failed: query=%q zoomed=%v", a.state.WidgetBoard.Query, tab0.Zoomed)
	}
	if _, exists := tab0.Panes[pBoard]; !exists {
		t.Fatalf("typing 'q' into board search must not close widget pane")
	}
	a.state.WidgetBoard.SearchActive = false
	a.closeFocusedPaneNow(ctx, false)

	// 3. Single-pane-tab PaneWidget close via prefix+x (no confirm modal, closes tab, keeps sibling tab & terminal).
	ws := a.state.CurrentWorkspace()
	a.state.AddWidgetTabWithFocus(0, "spaces", state.WidgetSpaces, true)
	if len(ws.Tabs) != 2 || ws.ActiveTab != 1 || ws.Tabs[1].Layout.PaneCount() != 1 {
		t.Fatalf("expected second single-pane widget tab, tabs=%d active=%d", len(ws.Tabs), ws.ActiveTab)
	}
	a.renderNow()
	sendPrefixKey(a, ctx, tcell.KeyRune, 'x', tcell.ModNone)
	if a.state.Modal != nil || len(ws.Tabs) != 1 || ws.ActiveTab != 0 {
		t.Fatalf("expected prefix+x on single-pane widget tab to close tab without modal, modal=%+v tabs=%d active=%d", a.state.Modal, len(ws.Tabs), ws.ActiveTab)
	}
	if _, ok := ws.Tabs[0].Panes[pTerm]; !ok {
		t.Fatalf("expected original terminal tab preserved")
	}

	// 4. All 4 PanelVertical x PanelSwapped dock resize arrow directions.
	resizeCases := []struct {
		orient  string
		swapped bool
		dock    layout.PaneID
		growKey rune
		isWidth bool
	}{
		{"horizontal", false, state.DockSpacesPaneID, 'l', true},
		{"horizontal", true, state.DockSpacesPaneID, 'h', true},
		{"vertical", false, state.DockSpacesPaneID, 'j', false},
		{"vertical", true, state.DockSpacesPaneID, 'k', false},
		{"horizontal", false, state.DockFilesPaneID, 'h', true},
		{"horizontal", true, state.DockFilesPaneID, 'l', true},
		{"vertical", false, state.DockFilesPaneID, 'k', false},
		{"vertical", true, state.DockFilesPaneID, 'j', false},
	}
	for _, tc := range resizeCases {
		a.state.PanelOrientation = tc.orient
		a.state.PanelSwapped = tc.swapped
		a.state.SidebarWidth = 28
		a.state.SidebarHeight = 12
		a.state.Drawer.Width = 36
		a.state.Drawer.Height = 12
		a.state.FocusDockPane(tc.dock)
		a.renderNow()
		var before, after int
		if tc.dock == state.DockSpacesPaneID {
			if tc.isWidth {
				before = a.state.SidebarWidth
			} else {
				before = a.state.SidebarHeight
			}
		} else {
			if tc.isWidth {
				before = a.state.Drawer.Width
			} else {
				before = a.state.Drawer.Height
			}
		}
		sendPrefixKey(a, ctx, tcell.KeyRune, 'r', tcell.ModNone)
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, tc.growKey, tcell.ModNone))
		if tc.dock == state.DockSpacesPaneID {
			if tc.isWidth {
				after = a.state.SidebarWidth
			} else {
				after = a.state.SidebarHeight
			}
		} else {
			if tc.isWidth {
				after = a.state.Drawer.Width
			} else {
				after = a.state.Drawer.Height
			}
		}
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
		if after <= before {
			t.Errorf("resize %s swapped=%v dock=%v key=%q expected grow (%d -> %d)", tc.orient, tc.swapped, tc.dock, tc.growKey, before, after)
		}
		if a.state.FocusedDockPane != tc.dock {
			t.Errorf("resize %s swapped=%v dock=%v lost dock focus: %v", tc.orient, tc.swapped, tc.dock, a.state.FocusedDockPane)
		}
	}
}

func TestLastPaneWidgetCloseConfirmsWorkspaceAndPaletteStackNavFromDock(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 36)
	a.cfg.ConfirmClose = false // must still confirm before cascading to CloseWorkspace
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	_, _, p1 := a.state.CurrentWorkspace(), a.state.CurrentTab(), a.state.CurrentTab().Panes[a.state.CurrentTab().Layout.Focus]
	p1.TerminalAddr = "t1"
	a.state.RecordLastTerminalFocused()

	// Multi-workspace case: second workspace has only 1 tab containing only a Board widget.
	a.state.AddWorkspace("second", "/srv/second", "", "")
	ws2 := a.state.Workspaces[1]
	tab2 := ws2.Tabs[0]
	for _, p := range tab2.Panes {
		p.Kind = state.PaneWidget
		p.Widget = state.WidgetBoard
		p.TerminalAddr = ""
	}
	a.state.SwitchWorkspace(1)
	a.renderNow()

	// q on last pane of last tab opens ConfirmCloseWorkspace (no "kill" wording) and preserves workspace.
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'q', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalConfirm || a.state.Modal.ConfirmAction != state.ConfirmCloseWorkspace {
		t.Fatalf("expected ConfirmCloseWorkspace on q for last widget pane, got %+v", a.state.Modal)
	}
	if strings.Contains(strings.ToLower(a.state.Modal.ConfirmMessage), "kill") {
		t.Fatalf("expected widget-only ConfirmCloseWorkspace without 'kill', got %q", a.state.Modal.ConfirmMessage)
	}
	if len(a.state.Workspaces) != 2 {
		t.Fatalf("expected second workspace preserved until confirmed, got %d", len(a.state.Workspaces))
	}
	a.state.Modal = nil

	// prefix+x also opens ConfirmCloseWorkspace and preserves workspace.
	sendPrefixKey(a, ctx, tcell.KeyRune, 'x', tcell.ModNone)
	if a.state.Modal == nil || a.state.Modal.ConfirmAction != state.ConfirmCloseWorkspace || len(a.state.Workspaces) != 2 {
		t.Fatalf("expected ConfirmCloseWorkspace on prefix+x, modal=%+v ws=%d", a.state.Modal, len(a.state.Workspaces))
	}
	a.state.Modal = nil

	// ModalPaneList pane:close also opens ConfirmCloseWorkspace and preserves workspace.
	sendPrefixKey(a, ctx, tcell.KeyRune, '.', tcell.ModNone)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'd', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.ConfirmAction != state.ConfirmCloseWorkspace || len(a.state.Workspaces) != 2 {
		t.Fatalf("expected ConfirmCloseWorkspace on pane:close, modal=%+v ws=%d", a.state.Modal, len(a.state.Workspaces))
	}
	a.state.Modal = nil

	// Single-workspace case: removing ws0 leaves only widget-only workspace; q still confirms instead of leaving 0 workspaces.
	a.state.CloseWorkspace(0)
	if len(a.state.Workspaces) != 1 {
		t.Fatalf("expected 1 workspace remaining, got %d", len(a.state.Workspaces))
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'q', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.ConfirmAction != state.ConfirmCloseWorkspace || len(a.state.Workspaces) != 1 {
		t.Fatalf("expected single-workspace ConfirmCloseWorkspace on q, modal=%+v ws=%d", a.state.Modal, len(a.state.Workspaces))
	}
	a.state.Modal = nil

	// L1: Command Palette "stack_next" opened via prefix+ctrl+p from DockSpacesPaneID cycles to DockHerdPaneID.
	a.state.SidebarVisible = true
	a.state.SidebarPanelMode = "tabbed"
	a.state.SidebarActiveTab = 0
	a.state.FocusDockPane(state.DockSpacesPaneID)
	a.renderNow()
	sendPrefixKey(a, ctx, tcell.KeyCtrlP, 0, tcell.ModCtrl)
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalPalette {
		t.Fatalf("expected ModalPalette, got %+v", a.state.Modal)
	}
	found := -1
	for i, it := range a.state.Modal.PaletteItems {
		if it.ID == "cmd:stack_next" {
			found = i
			break
		}
	}
	if found < 0 {
		t.Fatalf("cmd:stack_next not found in palette items")
	}
	a.state.Modal.Selected = found
	a.confirmPaletteSelection(ctx, a.state.Modal)
	if a.state.FocusedDockPane != state.DockHerdPaneID || a.state.SidebarActiveTab != 1 {
		t.Fatalf("expected palette cmd:stack_next from SPACES to cycle to HERD, dock=%v tab=%d toast=%q",
			a.state.FocusedDockPane, a.state.SidebarActiveTab, toastMsg(a))
	}

	// L1 (dock-aware palette action): ActionClosePane from Command Palette while on DockHerd hides sidebar without closing workspace.
	a.state.FocusDockPane(state.DockHerdPaneID)
	sendPrefixKey(a, ctx, tcell.KeyCtrlP, 0, tcell.ModCtrl)
	closeIdx := -1
	for i, it := range a.state.Modal.PaletteItems {
		if it.Action == int(config.ActionClosePane) {
			closeIdx = i
			break
		}
	}
	if closeIdx < 0 {
		t.Fatalf("ActionClosePane not found in palette items")
	}
	a.state.Modal.Selected = closeIdx
	a.confirmPaletteSelection(ctx, a.state.Modal)
	if a.state.SidebarVisible || len(a.state.Workspaces) != 1 || a.quit {
		t.Fatalf("expected palette ActionClosePane from dock to hide sidebar only, sb=%v ws=%d quit=%v",
			a.state.SidebarVisible, len(a.state.Workspaces), a.quit)
	}

	// M1(b): direct closeFocusedPaneNow(ctx, false) removing the last workspace sets a.quit = true (never stays at 0 workspaces).
	a.closeFocusedPaneNow(ctx, false)
	if len(a.state.Workspaces) != 0 || !a.quit {
		t.Fatalf("expected closeFocusedPaneNow leaving 0 workspaces to set a.quit=true, ws=%d quit=%v", len(a.state.Workspaces), a.quit)
	}
}

func TestZoomedDirectionalFocusCrossesToOuterDocks(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 140, 40)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/repo"}
	tab := a.state.CurrentTab()
	pLeft := tab.Layout.Focus
	tab.Panes[pLeft].TerminalAddr = "t1"
	a.state.RecordLastTerminalFocused()
	pRight := a.state.SplitPaneWithFocus(0, 0, pLeft, layout.SplitVertical, "t2", false).ID
	a.state.SidebarVisible = true
	a.state.SidebarPanelMode = "tabbed"
	a.state.SidebarActiveTab = 0
	a.state.Drawer.Open = true
	a.state.Drawer.PanelMode = "tabbed"
	a.state.Drawer.Tab = int(ui.DrawerTabFiles)

	// (a) Zoom left PaneTerminal: prefix+h jumps to left sidebar keeping tab.Zoomed=true;
	//     prefix+l and Esc return cleanly to zoomed left PaneTerminal.
	tab.Layout.SetFocus(pLeft)
	tab.Zoomed = true
	a.renderNow()
	sendPrefixKey(a, ctx, tcell.KeyRune, 'h', tcell.ModNone)
	if a.state.FocusedDockPane != state.DockSpacesPaneID || !tab.Zoomed {
		t.Fatalf("(a) expected prefix+h from zoomed left pane to focus DockSpaces keeping Zoomed=true, dock=%v zoomed=%v",
			a.state.FocusedDockPane, tab.Zoomed)
	}
	sendPrefixKey(a, ctx, tcell.KeyRune, 'l', tcell.ModNone)
	if a.state.FocusedDockPane != 0 || tab.Layout.Focus != pLeft || !tab.Zoomed {
		t.Fatalf("(a) expected prefix+l from sidebar to return to zoomed pLeft, dock=%v focus=%v zoomed=%v",
			a.state.FocusedDockPane, tab.Layout.Focus, tab.Zoomed)
	}
	sendPrefixKey(a, ctx, tcell.KeyLeft, 0, tcell.ModNone)
	if a.state.FocusedDockPane != state.DockSpacesPaneID || !tab.Zoomed {
		t.Fatalf("(a) expected prefix+Left from zoomed left pane to focus DockSpaces, dock=%v zoomed=%v",
			a.state.FocusedDockPane, tab.Zoomed)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.FocusedDockPane != 0 || tab.Layout.Focus != pLeft || !tab.Zoomed {
		t.Fatalf("(a) expected Esc from sidebar to return to zoomed pLeft, dock=%v focus=%v zoomed=%v",
			a.state.FocusedDockPane, tab.Layout.Focus, tab.Zoomed)
	}

	// (b) Zoom right PaneTerminal: first prefix+h focuses hidden left sibling staying zoomed;
	//     second prefix+h crosses into left sidebar keeping tab.Zoomed=true.
	tab.Layout.SetFocus(pRight)
	tab.Zoomed = true
	a.renderNow()
	sendPrefixKey(a, ctx, tcell.KeyRune, 'h', tcell.ModNone)
	if a.state.FocusedDockPane != 0 || tab.Layout.Focus != pLeft || !tab.Zoomed {
		t.Fatalf("(b) expected first prefix+h from zoomed right pane to focus hidden pLeft keeping Zoomed=true, dock=%v focus=%v zoomed=%v",
			a.state.FocusedDockPane, tab.Layout.Focus, tab.Zoomed)
	}
	sendPrefixKey(a, ctx, tcell.KeyRune, 'h', tcell.ModNone)
	if a.state.FocusedDockPane != state.DockSpacesPaneID || !tab.Zoomed {
		t.Fatalf("(b) expected second prefix+h to cross into DockSpaces keeping Zoomed=true, dock=%v zoomed=%v",
			a.state.FocusedDockPane, tab.Zoomed)
	}

	// (c) Zoomed outer sidebar dock: prefix+l unzooms sidebar and immediately focuses adjacent tab pane.
	tab.Zoomed = false
	tab.Layout.SetFocus(pLeft)
	a.state.FocusDockPane(state.DockSpacesPaneID)
	a.setPanelZoom(ctx, "sidebar", "on")
	a.renderNow()
	sendPrefixKey(a, ctx, tcell.KeyRune, 'l', tcell.ModNone)
	if a.state.EffectivePanelZoom() != "" || a.state.FocusedDockPane != 0 || tab.Layout.Focus != pLeft {
		t.Fatalf("(c) expected prefix+l from zoomed sidebar to unzoom and focus adjacent pLeft, pz=%q dock=%v focus=%v",
			a.state.EffectivePanelZoom(), a.state.FocusedDockPane, tab.Layout.Focus)
	}
}

func TestPaneListModalKeepToggleKeyAndClick(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 36)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo", Keep: false}
	tab := a.state.CurrentTab()
	tab.Panes[tab.Layout.Focus].TerminalAddr = "t1"
	a.state.RecordLastTerminalFocused()

	// 1. Offline / disconnected client shows clear error toast without crashing or flipping Keep.
	a.state.CoreConnected = false
	a.state.Modal = &state.ModalState{Kind: state.ModalPaneList, Selected: 0}
	a.renderNow()
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'K', tcell.ModShift))
	if a.state.Terminals["t1"].Keep || toastMsg(a) != "Not connected to herdr-core" || a.state.Modal == nil {
		t.Fatalf("expected offline keep guard, keep=%v toast=%q modal=%+v", a.state.Terminals["t1"].Keep, toastMsg(a), a.state.Modal)
	}

	// 2. Wire an in-memory framed hc server over net.Pipe() recording terminal.keep calls.
	cConn, sConn := net.Pipe()
	t.Cleanup(func() { _ = cConn.Close(); _ = sConn.Close() })
	var mu sync.Mutex
	var calls []hc.KeepParams
	done := make(chan struct{})
	go func() {
		defer close(done)
		br := bufio.NewReader(sConn)
		// Handshake: newline-delimited hello request -> newline-delimited hello response.
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		resp := []byte("{\"jsonrpc\":\"2.0\",\"id\":0,\"result\":{\"generation\":1,\"framed\":true,\"features\":[]}}\n")
		if _, err := sConn.Write(resp); err != nil {
			return
		}
		for {
			fr, err := hc.ReadFrame(br)
			if err != nil {
				return
			}
			var req struct {
				ID     int             `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(fr.Payload, &req); err != nil {
				return
			}
			if req.Method == "terminal.keep" {
				var kp hc.KeepParams
				if err := json.Unmarshal(req.Params, &kp); err == nil {
					mu.Lock()
					calls = append(calls, kp)
					mu.Unlock()
				}
			}
			reply, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			if _, err := sConn.Write(hc.EncodeFrame(0, hc.FrameData, reply)); err != nil {
				return
			}
		}
	}()
	client, err := hc.NewClient(ctx, cConn, cConn, cConn.Close)
	if err != nil {
		t.Fatalf("hc.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close(); <-done })
	a.setClient(client)
	a.state.CoreConnected = true

	// 3. Hotkey 'K' enables Keep in-place without closing ModalPaneList.
	a.state.Modal = &state.ModalState{Kind: state.ModalPaneList, Selected: 0}
	a.renderNow()
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'K', tcell.ModShift))
	if !a.state.Terminals["t1"].Keep || a.state.Modal == nil || toastMsg(a) != "t1 keep=true" {
		t.Fatalf("expected 'K' to enable keep in-place, keep=%v modal=%+v toast=%q", a.state.Terminals["t1"].Keep, a.state.Modal, toastMsg(a))
	}

	// 4. Mouse click on pane:keep disables Keep in-place without closing ModalPaneList.
	a.renderNow()
	clickModalBtn(t, a, ctx, "pane:keep")
	if a.state.Terminals["t1"].Keep || a.state.Modal == nil || toastMsg(a) != "t1 keep=false" {
		t.Fatalf("expected clicking pane:keep to disable keep in-place, keep=%v modal=%+v toast=%q", a.state.Terminals["t1"].Keep, a.state.Modal, toastMsg(a))
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 || calls[0].Terminal != "t1" || !calls[0].Keep || calls[1].Terminal != "t1" || calls[1].Keep {
		t.Fatalf("unexpected terminal.keep RPC calls: %+v", calls)
	}

	// 5. L1: Shift+C ('C') in ModalPaneList is a no-op when PendingResume == nil (even with LastAgent set),
	//    and clears resume metadata when PendingResume != nil.
	p1 := tab.Panes[tab.Layout.Focus]
	p1.LastAgent = &state.PersistedAgentSession{AgentKey: "claude", SessionID: "s1"}
	p1.PendingResume = nil
	a.state.Toast = nil
	a.state.Modal = &state.ModalState{Kind: state.ModalPaneList, Selected: 0}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'C', tcell.ModShift))
	if p1.LastAgent == nil || a.state.Modal == nil || toastMsg(a) != "" {
		t.Fatalf("expected Shift+C with PendingResume==nil to be a no-op, last=%+v modal=%+v toast=%q", p1.LastAgent, a.state.Modal, toastMsg(a))
	}
	p1.PendingResume = &state.PendingAgentResume{AgentKey: "claude", AgentName: "Claude"}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'C', tcell.ModShift))
	if p1.PendingResume != nil || p1.LastAgent != nil || a.state.Modal != nil {
		t.Fatalf("expected Shift+C with PendingResume!=nil to clear metadata and close modal, pending=%+v last=%+v modal=%+v", p1.PendingResume, p1.LastAgent, a.state.Modal)
	}
}
