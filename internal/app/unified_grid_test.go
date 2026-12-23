package app

import (
	"context"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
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
	a.state.Toast = nil
	sendPrefix(tcell.KeyRune, '[', tcell.ModNone)
	if a.state.Mode != state.ModeNormal || a.state.FocusedDockPane != state.DockSpacesPaneID || a.state.Toast == nil || a.state.Toast.Message != "Action requires a terminal pane" {
		t.Fatalf("prefix+[ from SPACES must guard terminal-only action and keep dock focus: mode=%v dock=%v toast=%+v",
			a.state.Mode, a.state.FocusedDockPane, a.state.Toast)
	}
	a.returnFocusToTerminal()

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

	// 11. L4: custom non-prefix direct bindings pressed inside a focused dock return focus to terminal.
	a.screen.SetSize(120, 36)
	a.state.SidebarVisible = true
	a.renderNow()
	customKeys := config.DefaultKeyBindings()
	customKeys.NextTab = []string{"alt+n"}
	customKeys.CyclePaneNext = []string{"alt+o"}
	customKM, diags := config.BuildKeymap(customKeys)
	if len(diags) != 0 {
		t.Fatalf("unexpected keymap diags: %v", diags)
	}
	origKM := a.keymap
	a.keymap = customKM
	t.Cleanup(func() { a.keymap = origKM })

	ws.ActiveTab = 0
	focusDock(state.DockSpacesPaneID)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'n', tcell.ModAlt))
	if ws.ActiveTab != 1 || a.state.FocusedDockPane != 0 || a.state.Mode != state.ModeNormal {
		t.Fatalf("direct alt+n in SPACES must switch tab and leave dock: tab=%d dock=%v mode=%v",
			ws.ActiveTab, a.state.FocusedDockPane, a.state.Mode)
	}
	ws.ActiveTab = 0
	tab0.Layout.SetFocus(p1ID)
	focusDock(state.DockSpacesPaneID)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'o', tcell.ModAlt))
	if tab0.Layout.Focus != p2.ID || a.state.FocusedDockPane != 0 || a.state.Mode != state.ModeNormal {
		t.Fatalf("direct alt+o in SPACES must cycle pane and leave dock: focus=%v want=%v dock=%v mode=%v",
			tab0.Layout.Focus, p2.ID, a.state.FocusedDockPane, a.state.Mode)
	}
}

func TestM1CStatusBarNoWidgetChipsPaneMenuAndShipMenuBadges(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 160, 36)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	ws := a.state.CurrentWorkspace()
	tab := ws.Tabs[0]
	tab.Panes[tab.Layout.Focus].TerminalAddr = "t1"
	a.state.SidebarVisible = false
	a.state.Drawer.Open = false
	a.renderNow()

	// 1. Desktop status bar keeps SHIP & KEYS pills and omits redundant Spaces/Herd/Files/Changes/Board chips.
	if a.geom.StatusShipRect.Empty() || a.geom.StatusKeysRect.Empty() {
		t.Fatalf("expected desktop SHIP and KEYS pills: ship=%+v keys=%+v", a.geom.StatusShipRect, a.geom.StatusKeysRect)
	}
	var statusLine strings.Builder
	for x := 0; x < 160; x++ {
		r, _, _, _ := a.screen.GetContent(x, a.geom.StatusBarRect.Y)
		statusLine.WriteRune(r)
	}
	for _, unwanted := range []string{"Spaces", "Herd", "Files", "Changes", "Board", "▤", "✦", "⊞", "⎇", "▦"} {
		if strings.Contains(statusLine.String(), unwanted) {
			t.Fatalf("status bar must not render redundant widget chip %q: %q", unwanted, statusLine.String())
		}
	}

	// 2. SHIP menu still reflects live open/focus badges for core widgets.
	a.state.SidebarPanelMode = "tabbed"
	a.state.SidebarActiveTab = 0
	a.toggleSpacesPanel(ctx, false)
	if !a.state.SidebarVisible || a.state.FocusedDockPane != state.DockSpacesPaneID {
		t.Fatalf("toggleSpacesPanel must open & focus Spaces: vis=%v dock=%v", a.state.SidebarVisible, a.state.FocusedDockPane)
	}
	items := ui.BuildShipMenuItemsForViewport(a.state, false)
	if items[1].Badge != "focus" || items[2].Badge != "" {
		t.Fatalf("expected tabbed SHIP menu Spaces='focus' Herd='', got spaces=%+v herd=%+v", items[1], items[2])
	}
	a.state.ClearDockFocus()
	itemsUnfocused := ui.BuildShipMenuItemsForViewport(a.state, false)
	if itemsUnfocused[1].Badge != "open" || itemsUnfocused[2].Badge != "" {
		t.Fatalf("expected tabbed SHIP menu Spaces='open' Herd='', got spaces=%+v herd=%+v", itemsUnfocused[1], itemsUnfocused[2])
	}

	// 3. prefix+. opens context-aware ⋮ menu for focused dock or terminal pane.
	sendPrefixDot := func() {
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, '.', tcell.ModNone))
	}
	a.state.FocusDockPane(state.DockSpacesPaneID)
	sendPrefixDot()
	if a.state.Modal == nil || a.state.Modal.RowActionKind != "left_drawer" || !a.state.IsSidebarFocused() {
		t.Fatalf("prefix+. in Spaces must open left_drawer menu keeping dock focus: modal=%+v dock=%v", a.state.Modal, a.state.FocusedDockPane)
	}
	a.state.Modal = nil
	a.state.Drawer.Open = true
	a.state.FocusDockPane(state.DockFilesPaneID)
	sendPrefixDot()
	if a.state.Modal == nil || a.state.Modal.RowActionKind != "right_drawer" || !a.state.IsDrawerFocused() {
		t.Fatalf("prefix+. in Files must open right_drawer menu keeping dock focus: modal=%+v dock=%v", a.state.Modal, a.state.FocusedDockPane)
	}
	a.state.Modal = nil
	a.state.ClearDockFocus()
	sendPrefixDot()
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalPaneList || !a.state.Modal.HasAnchor {
		t.Fatalf("prefix+. in terminal pane must open anchored ModalPaneList, got %+v", a.state.Modal)
	}
}

func TestDrawerAndSidebarTabbedClicksFocusSyncAndHitPaddingR109b(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 140, 36)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	ws := a.state.CurrentWorkspace()
	tab := ws.Tabs[0]
	pCenter := tab.Layout.Focus
	tab.Panes[pCenter].TerminalAddr = "t1"
	a.state.SidebarVisible = true
	a.state.SidebarPanelMode = "tabbed"
	a.state.SidebarActiveTab = 0
	a.state.Drawer.Open = true
	a.state.Drawer.PanelMode = "tabbed"
	a.state.Drawer.Tab = int(ui.DrawerTabFiles)
	a.state.ClearDockFocus()
	a.renderNow()

	if a.geom.Drawer.Rect.Y != 1 || a.geom.Drawer.ResizeMinY != 2 {
		t.Fatalf("expected horizontal desktop headerAboveBox drawer (Y=1, ResizeMinY=2), got rect=%+v resizeMinY=%d",
			a.geom.Drawer.Rect, a.geom.Drawer.ResizeMinY)
	}
	drawerBtn := func(id string) ui.ModalButtonHit {
		for _, b := range a.geom.Drawer.Buttons {
			if b.ID == id {
				return b
			}
		}
		t.Fatalf("drawer button %q not found in %+v", id, a.geom.Drawer.Buttons)
		return ui.ModalButtonHit{}
	}
	click := func(x, y int) {
		a.handleMouse(ctx, tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
		a.handleMouse(ctx, tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
	}
	filesBtn := drawerBtn("tab:files")
	changesBtn := drawerBtn("tab:changes")

	// 1. EventFocus/recomputeAndSync without an intervening renderNow() must preserve a.geom.Drawer
	//    so the very first click on CHANGES switches tab and focuses DockChangesPaneID.
	a.windowFocused = false
	a.handleTcellEvent(ctx, tcell.NewEventFocus(true))
	a.recomputeAndSync(ctx)
	if a.geom.Drawer.Rect.Empty() {
		t.Fatalf("r109b: recomputeAndSync wiped a.geom.Drawer.Rect")
	}
	click(changesBtn.Rect.X+1, changesBtn.Rect.Y)
	if a.state.Drawer.Tab != int(ui.DrawerTabChanges) || a.state.FocusedDockPane != state.DockChangesPaneID {
		t.Fatalf("r109b: first click on CHANGES after recomputeAndSync failed: tab=%d dock=%v",
			a.state.Drawer.Tab, a.state.FocusedDockPane)
	}

	// 2. Switching CHANGES -> FILES -> CHANGES while already drawer-focused (wasDrawer==true)
	//    keeps FocusedDockPane and a.geom.Panes in sync, and prefix+h jumps back to center tab pane.
	click(filesBtn.Rect.X+1, filesBtn.Rect.Y)
	if a.state.Drawer.Tab != int(ui.DrawerTabFiles) || a.state.FocusedDockPane != state.DockFilesPaneID {
		t.Fatalf("r109b: click FILES while focused failed: tab=%d dock=%v", a.state.Drawer.Tab, a.state.FocusedDockPane)
	}
	click(changesBtn.Rect.X+1, changesBtn.Rect.Y)
	if a.state.Drawer.Tab != int(ui.DrawerTabChanges) || a.state.FocusedDockPane != state.DockChangesPaneID {
		t.Fatalf("r109b: click CHANGES while focused failed: tab=%d dock=%v", a.state.Drawer.Tab, a.state.FocusedDockPane)
	}
	foundFocusedChanges := false
	for _, pr := range a.geom.Panes {
		if pr.ID == state.DockChangesPaneID && pr.IsFocused {
			foundFocusedChanges = true
		}
	}
	if !foundFocusedChanges {
		t.Fatalf("r109b: expected DockChangesPaneID focused in a.geom.Panes after tab click, got %+v", a.geom.Panes)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'h', tcell.ModNone))
	if a.state.FocusedDockPane != 0 || tab.Layout.Focus != pCenter {
		t.Fatalf("r109b: prefix+h from CHANGES did not jump back to center tab pane: dock=%v focus=%v want=%v",
			a.state.FocusedDockPane, tab.Layout.Focus, pCenter)
	}

	// 3. Forgiving hitboxes: Y=0 (topPad above tab pills), Y=1 (row + 1-col gap), and Y=2 (top border under pills)
	//    all switch cleanly, while (DrawerRect.X, 2) still starts dragDrawerWidth resize!
	a.renderNow()
	filesBtn = drawerBtn("tab:files")
	changesBtn = drawerBtn("tab:changes")
	click(filesBtn.Rect.X+1, 0) // Y=0 above FILES
	if a.state.Drawer.Tab != int(ui.DrawerTabFiles) || a.state.FocusedDockPane != state.DockFilesPaneID {
		t.Fatalf("r109b: Y=0 above FILES failed: tab=%d dock=%v", a.state.Drawer.Tab, a.state.FocusedDockPane)
	}
	click(changesBtn.Rect.X+1, 0) // Y=0 above CHANGES
	if a.state.Drawer.Tab != int(ui.DrawerTabChanges) || a.state.FocusedDockPane != state.DockChangesPaneID {
		t.Fatalf("r109b: Y=0 above CHANGES failed: tab=%d dock=%v", a.state.Drawer.Tab, a.state.FocusedDockPane)
	}
	click(changesBtn.Rect.X-1, 1) // 1-col visual gap between FILES and CHANGES -> FILES
	if a.state.Drawer.Tab != int(ui.DrawerTabFiles) || a.state.FocusedDockPane != state.DockFilesPaneID {
		t.Fatalf("r109b: 1-col gap between FILES and CHANGES failed: tab=%d dock=%v", a.state.Drawer.Tab, a.state.FocusedDockPane)
	}
	click(changesBtn.Rect.X+1, 2) // Y=2 inert top border under CHANGES
	if a.state.Drawer.Tab != int(ui.DrawerTabChanges) || a.state.FocusedDockPane != state.DockChangesPaneID {
		t.Fatalf("r109b: Y=2 top border under CHANGES failed: tab=%d dock=%v", a.state.Drawer.Tab, a.state.FocusedDockPane)
	}
	click(a.geom.Drawer.Rect.X, 0) // Y=0 left inset -> FILES
	if a.state.Drawer.Tab != int(ui.DrawerTabFiles) {
		t.Fatalf("r109b: (DrawerRect.X, 0) failed to hit FILES: tab=%d", a.state.Drawer.Tab)
	}
	// (DrawerRect.X, 2) MUST still initiate dragDrawerWidth resize!
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.Drawer.Rect.X, 2, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragDrawerWidth {
		t.Fatalf("r109b: expected dragDrawerWidth at (DrawerRect.X, 2), got drag=%v", a.drag.kind)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.Drawer.Rect.X, 2, tcell.ButtonNone, tcell.ModNone))

	// 4. Symmetric SPACES / HERD tabbed clicks (Y=0, Y=2, gap) and DockHerdPaneID sync.
	a.renderNow()
	if a.geom.SidebarRect.Y != 1 || a.geom.SidebarResizeMinY != 2 {
		t.Fatalf("expected horizontal desktop headerAboveBox sidebar (Y=1, ResizeMinY=2), got rect=%+v resizeMinY=%d",
			a.geom.SidebarRect, a.geom.SidebarResizeMinY)
	}
	click(a.geom.SidebarTabHerdRect.X+1, 0) // Y=0 above HERD
	if a.state.SidebarActiveTab != 1 || a.state.FocusedDockPane != state.DockHerdPaneID {
		t.Fatalf("r109b: Y=0 above HERD failed: tab=%d dock=%v (want %v)", a.state.SidebarActiveTab, a.state.FocusedDockPane, state.DockHerdPaneID)
	}
	click(a.geom.SidebarTabHerdRect.X-1, 1) // 1-col gap -> SPACES
	if a.state.SidebarActiveTab != 0 || a.state.FocusedDockPane != state.DockSpacesPaneID {
		t.Fatalf("r109b: gap between SPACES and HERD failed: tab=%d dock=%v", a.state.SidebarActiveTab, a.state.FocusedDockPane)
	}
	click(a.geom.SidebarTabHerdRect.X+1, 2) // Y=2 top border under HERD
	if a.state.SidebarActiveTab != 1 || a.state.FocusedDockPane != state.DockHerdPaneID {
		t.Fatalf("r109b: Y=2 top border under HERD failed: tab=%d dock=%v", a.state.SidebarActiveTab, a.state.FocusedDockPane)
	}
}
