package app

import (
	"context"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func TestUnifiedRootGridSpatialFocusAndModes(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 36)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	_, _, termPane := a.state.FocusedPane()
	termPane.TerminalAddr = "t1"
	a.state.RecordLastTerminalFocused()
	a.state.SidebarVisible = true
	a.state.SidebarPanelMode = "tabbed"
	a.state.SidebarActiveTab = 0
	a.state.Drawer.Open = true
	a.state.Drawer.PanelMode = "tabbed"
	a.state.Drawer.Tab = 0
	a.renderNow()

	// 1. Flat geom.Panes contains DockSpaces, center terminal, and DockFiles; SplitBorders contains dock borders.
	hasPane := func(id layout.PaneID) bool {
		for _, p := range a.geom.Panes {
			if p.ID == id {
				return true
			}
		}
		return false
	}
	if !hasPane(state.DockSpacesPaneID) || !hasPane(termPane.ID) || !hasPane(state.DockFilesPaneID) {
		t.Fatalf("expected unified geom.Panes to contain spaces+term+files, got %+v", a.geom.Panes)
	}
	var sawSidebarBorder, sawDrawerBorder bool
	for _, sb := range a.geom.SplitBorders {
		if sb.Source == "dock:sidebar" {
			sawSidebarBorder = true
		}
		if sb.Source == "dock:drawer" {
			sawDrawerBorder = true
		}
	}
	if !sawSidebarBorder || !sawDrawerBorder {
		t.Fatalf("expected dock:sidebar and dock:drawer in geom.SplitBorders, got %+v", a.geom.SplitBorders)
	}

	// 2. Seamless prefix+h/l spatial navigation crosses Spaces <-> center terminal <-> Files in ModeNormal.
	a.focusDir(ctx, layout.NavLeft)
	if a.state.Mode != state.ModeNormal || a.state.FocusedDockPane != state.DockSpacesPaneID {
		t.Fatalf("expected NavLeft from terminal to focus DockSpaces in ModeNormal, mode=%v dock=%v",
			a.state.Mode, a.state.FocusedDockPane)
	}
	a.focusDir(ctx, layout.NavRight)
	if a.state.FocusedDockPane != 0 {
		t.Fatalf("expected NavRight from DockSpaces to return to terminal, got dock=%v", a.state.FocusedDockPane)
	}
	a.focusDir(ctx, layout.NavRight)
	if a.state.FocusedDockPane != state.DockFilesPaneID {
		t.Fatalf("expected NavRight from terminal to focus DockFiles, got dock=%v", a.state.FocusedDockPane)
	}
	a.focusDir(ctx, layout.NavLeft)
	if a.state.FocusedDockPane != 0 {
		t.Fatalf("expected NavLeft from DockFiles to return to terminal, got dock=%v", a.state.FocusedDockPane)
	}

	// 3. PanelSwapped reverses spatial order cleanly (Files left, Spaces right).
	a.state.PanelSwapped = true
	a.renderNow()
	a.focusDir(ctx, layout.NavLeft)
	if a.state.FocusedDockPane != state.DockFilesPaneID {
		t.Fatalf("expected swapped NavLeft to focus DockFiles, got dock=%v", a.state.FocusedDockPane)
	}
	a.focusDir(ctx, layout.NavRight)
	a.focusDir(ctx, layout.NavRight)
	if a.state.FocusedDockPane != state.DockSpacesPaneID {
		t.Fatalf("expected swapped NavRight twice to focus DockSpaces, got dock=%v", a.state.FocusedDockPane)
	}
	a.state.ClearDockFocus()
	a.state.PanelSwapped = false

	// 4. PanelVertical supports NavUp / NavDown across top/bottom dock widgets.
	a.state.PanelOrientation = "vertical"
	a.renderNow()
	a.focusDir(ctx, layout.NavUp)
	if a.state.FocusedDockPane != state.DockSpacesPaneID {
		t.Fatalf("expected vertical NavUp to focus DockSpaces, got dock=%v", a.state.FocusedDockPane)
	}
	a.focusDir(ctx, layout.NavDown)
	a.focusDir(ctx, layout.NavDown)
	if a.state.FocusedDockPane != state.DockFilesPaneID {
		t.Fatalf("expected vertical NavDown twice to focus DockFiles, got dock=%v", a.state.FocusedDockPane)
	}
	a.state.ClearDockFocus()
	a.state.PanelOrientation = "auto"

	// 5. ZenMode hides dock widgets cleanly so geom.Panes holds only tab panes.
	a.toggleZenMode(ctx)
	a.renderNow()
	if hasPane(state.DockSpacesPaneID) || hasPane(state.DockFilesPaneID) {
		t.Fatalf("expected ZenMode to omit dock panes from geom.Panes, got %+v", a.geom.Panes)
	}
	a.toggleZenMode(ctx)
	a.renderNow()

	// 6. Root Esc on focused outer dock widget returns focus straight to LastTerminalPane in ModeNormal.
	a.state.FocusDockPane(state.DockSpacesPaneID)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.FocusedDockPane != 0 || a.state.Mode != state.ModeNormal {
		t.Fatalf("expected Esc on DockSpaces to restore terminal focus in ModeNormal, dock=%v mode=%v",
			a.state.FocusedDockPane, a.state.Mode)
	}
}

func TestM1BLeaveDockFocusMatrixAndInvariants(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 36)
	a.windowFocused = true
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/repo"}
	a.state.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/repo"}
	ws := a.state.CurrentWorkspace()
	tab0 := ws.Tabs[0]
	tab0.Panes[tab0.Layout.Focus].TerminalAddr = "t1"
	p1ID := tab0.Layout.Focus
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	if p2 == nil {
		t.Fatalf("expected vertical split pane")
	}
	tab0.Layout.SetFocus(p1ID)
	a.state.AddTab(a.state.ActiveWorkspace, "second", "t3")
	ws.ActiveTab = 0
	a.state.SidebarVisible = true
	a.state.SidebarPanelMode = "tabbed"
	a.state.SidebarActiveTab = 0
	a.state.Drawer.Open = true
	a.state.Drawer.PanelMode = "tabbed"
	a.state.Drawer.Tab = 0
	a.renderNow()

	sendPrefix := func(k tcell.Key, r rune, mod tcell.ModMask) {
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
		a.handleKey(ctx, tcell.NewEventKey(k, r, mod))
	}
	focusDock := func(id layout.PaneID) {
		a.state.FocusDockPane(id)
		a.renderNow()
	}

	// 1. M1: isHumanFocusedTerminal is false for every focused dock widget, true on terminal.
	a.state.ClearDockFocus()
	if !a.isHumanFocusedTerminal("t1") {
		t.Fatalf("expected isHumanFocusedTerminal(t1)=true when terminal focused")
	}
	for _, dockID := range []layout.PaneID{
		state.DockSpacesPaneID, state.DockHerdPaneID, state.DockFilesPaneID, state.DockChangesPaneID,
	} {
		a.state.FocusDockPane(dockID)
		if a.isHumanFocusedTerminal("t1") {
			t.Fatalf("expected isHumanFocusedTerminal(t1)=false when dock %v is focused", dockID)
		}
	}
	a.state.ClearDockFocus()

	// 2. H1: prefix+w, Enter activates workspace row and returns keyboard to terminal.
	focusDock(state.DockSpacesPaneID)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if a.state.FocusedDockPane != 0 || a.state.Mode != state.ModeNormal {
		t.Fatalf("Enter in SPACES must return focus to terminal: dock=%v mode=%v", a.state.FocusedDockPane, a.state.Mode)
	}

	// 3. H1: prefix+w, prefix+Z and prefix+f, prefix+Z enter Zen and clear dock focus.
	for _, dockID := range []layout.PaneID{state.DockSpacesPaneID, state.DockFilesPaneID} {
		focusDock(dockID)
		sendPrefix(tcell.KeyRune, 'Z', tcell.ModNone)
		if !a.state.ZenMode || a.state.FocusedDockPane != 0 || a.state.Mode != state.ModeNormal {
			t.Fatalf("Zen from dock %v must clear dock focus: zen=%v dock=%v mode=%v",
				dockID, a.state.ZenMode, a.state.FocusedDockPane, a.state.Mode)
		}
		sendPrefix(tcell.KeyRune, 'Z', tcell.ModNone) // restore
		a.renderNow()
	}

	// 4. H1: prefix+w, prefix+tab / prefix+shift+tab move layout focus AND return keyboard to terminal.
	focusDock(state.DockSpacesPaneID)
	sendPrefix(tcell.KeyTab, 0, tcell.ModNone)
	if a.state.FocusedDockPane != 0 || tab0.Layout.Focus != p2.ID {
		t.Fatalf("prefix+tab from SPACES must move to p2 and leave dock: dock=%v focus=%v want=%v",
			a.state.FocusedDockPane, tab0.Layout.Focus, p2.ID)
	}
	focusDock(state.DockSpacesPaneID)
	sendPrefix(tcell.KeyBacktab, 0, tcell.ModNone)
	if a.state.FocusedDockPane != 0 || tab0.Layout.Focus != p1ID {
		t.Fatalf("prefix+shift+tab from SPACES must move to p1 and leave dock: dock=%v focus=%v want=%v",
			a.state.FocusedDockPane, tab0.Layout.Focus, p1ID)
	}

	// 5. H1: prefix+n / prefix+p from docks switch tab AND return keyboard to terminal.
	focusDock(state.DockSpacesPaneID)
	sendPrefix(tcell.KeyRune, 'n', tcell.ModNone)
	if a.state.FocusedDockPane != 0 || ws.ActiveTab != 1 {
		t.Fatalf("prefix+n from SPACES must switch tab and leave dock: dock=%v tab=%d", a.state.FocusedDockPane, ws.ActiveTab)
	}
	focusDock(state.DockFilesPaneID)
	sendPrefix(tcell.KeyRune, 'p', tcell.ModNone)
	if a.state.FocusedDockPane != 0 || ws.ActiveTab != 0 {
		t.Fatalf("prefix+p from FILES must switch tab and leave dock: dock=%v tab=%d", a.state.FocusedDockPane, ws.ActiveTab)
	}

	// 6. H1: spatial prefix+l from SPACES and prefix+h from FILES still start from prevDock.
	tab0.Layout.SetFocus(p2.ID)
	focusDock(state.DockSpacesPaneID)
	sendPrefix(tcell.KeyRune, 'l', tcell.ModNone)
	if a.state.FocusedDockPane != 0 || tab0.Layout.Focus != p1ID {
		t.Fatalf("prefix+l from SPACES must land on adjacent p1: dock=%v focus=%v want=%v",
			a.state.FocusedDockPane, tab0.Layout.Focus, p1ID)
	}
	focusDock(state.DockFilesPaneID)
	sendPrefix(tcell.KeyRune, 'h', tcell.ModNone)
	if a.state.FocusedDockPane != 0 || tab0.Layout.Focus != p2.ID {
		t.Fatalf("prefix+h from FILES must land on adjacent p2: dock=%v focus=%v want=%v",
			a.state.FocusedDockPane, tab0.Layout.Focus, p2.ID)
	}

	// 7. H1 + L1: prefix+? and prefix+[ from unzoomed dock clear dock focus cleanly.
	focusDock(state.DockSpacesPaneID)
	sendPrefix(tcell.KeyRune, '?', tcell.ModNone)
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalHelp || a.state.FocusedDockPane != 0 {
		t.Fatalf("prefix+? from unzoomed SPACES must open Help and clear dock focus: modal=%v dock=%v",
			a.state.Modal, a.state.FocusedDockPane)
	}
	a.state.Modal = nil
	vt1 := attachTestPaneForGraphics(a, p1ID, "t1")
	t.Cleanup(func() { vt1.Close() })
	tab0.Layout.SetFocus(p1ID)
	focusDock(state.DockSpacesPaneID)
	sendPrefix(tcell.KeyRune, '[', tcell.ModNone)
	if a.state.Mode != state.ModeCopy || a.state.FocusedDockPane != 0 {
		t.Fatalf("prefix+[ from SPACES must enter CopyMode with dock cleared: mode=%v dock=%v",
			a.state.Mode, a.state.FocusedDockPane)
	}
	a.exitCopyMode()

	// 8. L2: ZoomedPaneID remains dock-only (0) on tab zoom; EffectiveZoomedPaneID tracks focus.
	tab0.Layout.SetFocus(p1ID)
	sendPrefix(tcell.KeyRune, 'z', tcell.ModNone)
	if !tab0.Zoomed || a.state.ZoomedPaneID != 0 || a.state.EffectiveZoomedPaneID() != p1ID {
		t.Fatalf("tab zoom must keep ZoomedPaneID=0 and derive %v: zoomed=%v zID=%v eff=%v",
			p1ID, tab0.Zoomed, a.state.ZoomedPaneID, a.state.EffectiveZoomedPaneID())
	}
	sendPrefix(tcell.KeyTab, 0, tcell.ModNone)
	if a.state.ZoomedPaneID != 0 || a.state.EffectiveZoomedPaneID() != p2.ID {
		t.Fatalf("tab zoom focus move must keep ZoomedPaneID=0 and derive %v: zID=%v eff=%v",
			p2.ID, a.state.ZoomedPaneID, a.state.EffectiveZoomedPaneID())
	}
	sendPrefix(tcell.KeyRune, 'z', tcell.ModNone)

	// 9. H1 safety-net invariant: hidden sidebar/drawer on desktop clears dock focus.
	a.state.FocusDockPane(state.DockSpacesPaneID)
	a.state.SidebarVisible = false
	a.renderNow()
	if a.state.FocusedDockPane != 0 {
		t.Fatalf("hidden sidebar must clear DockSpaces focus, got %v", a.state.FocusedDockPane)
	}
	a.state.SidebarVisible = true
	a.state.FocusDockPane(state.DockFilesPaneID)
	a.state.Drawer.Open = false
	a.renderNow()
	if a.state.FocusedDockPane != 0 {
		t.Fatalf("closed drawer must clear DockFiles focus, got %v", a.state.FocusedDockPane)
	}

	// 10. H1 mobile: prefix+w, Esc and prefix+a, Esc close MobileInboxOpen and clear dock focus.
	a.screen.SetSize(60, 30)
	a.renderNow()
	for _, r := range []rune{'w', 'a'} {
		sendPrefix(tcell.KeyRune, r, tcell.ModNone)
		if !a.state.MobileInboxOpen || !a.state.IsSidebarFocused() {
			t.Fatalf("mobile prefix+%c must open inbox and focus sidebar: open=%v dock=%v",
				r, a.state.MobileInboxOpen, a.state.FocusedDockPane)
		}
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
		if a.state.MobileInboxOpen || a.state.FocusedDockPane != 0 || a.state.Mode != state.ModeNormal {
			t.Fatalf("mobile Esc after prefix+%c must close inbox and clear dock focus: open=%v dock=%v mode=%v",
				r, a.state.MobileInboxOpen, a.state.FocusedDockPane, a.state.Mode)
		}
	}
}
