package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

func newOfflineDesktopTestApp(t *testing.T, w, h int) (*App, tcell.SimulationScreen) {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	t.Cleanup(func() { sim.Fini() })
	sim.SetSize(w, h)

	dir := t.TempDir()
	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(dir, "config.toml"),
		InitialCwd: dir,
	})
	a.state.CoreConnected = true
	a.state.SidebarVisible = true
	a.state.SidebarWidth = 30
	a.state.SidebarHeight = 10
	a.state.Drawer.Width = 44
	a.state.Drawer.Height = 14
	a.state.Terminals["t1"] = &hc.Terminal{
		Address:    "t1",
		State:      "live",
		Cwd:        dir,
		Foreground: &hc.Foreground{Name: "claude"},
	}
	a.state.AddWorkspace("demo", dir, "", "t1")
	a.renderNow()
	return a, sim
}

func TestDesktopShipMenuPillClickAndPrefixSpace(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 32)

	// 1. Desktop status bar has clickable SHIP pill right beside KEYS.
	if a.geom.StatusShipRect.Empty() || a.geom.StatusKeysRect.Empty() {
		t.Fatalf("expected desktop StatusShipRect and StatusKeysRect, got ship=%+v keys=%+v",
			a.geom.StatusShipRect, a.geom.StatusKeysRect)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.StatusShipRect.X+1, a.geom.StatusShipRect.Y, tcell.Button1, tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalShipMenu || !a.modalMouseDown {
		t.Fatalf("expected SHIP pill click to open ModalShipMenu with modalMouseDown=true, got modal=%+v down=%v",
			a.state.Modal, a.modalMouseDown)
	}
	// Release mouse then press Esc to dismiss.
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.StatusShipRect.X+1, a.geom.StatusShipRect.Y, tcell.ButtonNone, tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.Modal != nil {
		t.Fatalf("expected Esc to close ModalShipMenu")
	}

	// 2. prefix+space opens ModalShipMenu; pressing prefix+space again toggles closed.
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalShipMenu {
		t.Fatalf("expected prefix+space -> ModalShipMenu, got %+v", a.state.Modal)
	}
	a.state.Modal = nil

	// 3. prefix+ctrl+p still opens Command Palette.
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlP, 0, tcell.ModCtrl))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalPalette {
		t.Fatalf("expected prefix+ctrl+p -> ModalPalette, got %+v", a.state.Modal)
	}
}

func TestPanelGroupZoomSidebarDrawerControlAndGraphics(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 32)
	a.state.Drawer.Open = true
	a.renderNow()

	// 1. Bare 'z' in SPACES toggles sidebar group zoom; Esc unzooms while staying focused on sidebar dock.
	a.state.FocusDockPane(state.DockSpacesPaneID)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	a.renderNow()
	if a.state.EffectivePanelZoom() != "sidebar" || a.geom.PanelZoom != "sidebar" || a.geom.SidebarRect.W != 120 || len(a.geom.Panes) != 1 || a.geom.Panes[0].ID != state.DockSpacesPaneID {
		t.Fatalf("expected SPACES 'z' to zoom sidebar full-width, got state=%q geom=%q rect=%+v panes=%+v",
			a.state.EffectivePanelZoom(), a.geom.PanelZoom, a.geom.SidebarRect, a.geom.Panes)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	a.renderNow()
	if a.state.EffectivePanelZoom() != "" || !a.state.IsSidebarFocused() || !a.geom.DrawerOpen || len(a.geom.Panes) == 0 {
		t.Fatalf("expected Esc to unzoom sidebar and restore layout while keeping sidebar focus: pz=%q dock=%v drawer=%v panes=%d",
			a.state.EffectivePanelZoom(), a.state.FocusedDockPane, a.geom.DrawerOpen, len(a.geom.Panes))
	}

	// 2. Bare 'z' in HERD keeps snooze behavior (must NOT hijack snooze), while prefix+z zooms HERD!
	a.state.NavigateSection = 1
	a.state.SidebarActiveTab = 1
	a.renderNow()
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	if a.state.EffectivePanelZoom() != "" {
		t.Fatalf("bare 'z' in HERD must preserve snooze and not zoom panel, got PanelZoom=%q", a.state.EffectivePanelZoom())
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	a.renderNow()
	if a.state.EffectivePanelZoom() != "sidebar" || a.geom.PanelZoom != "sidebar" {
		t.Fatalf("expected prefix+z in HERD to zoom sidebar, got state=%q geom=%q", a.state.EffectivePanelZoom(), a.geom.PanelZoom)
	}
	// Clicking SidebarZoomRect unzooms.
	if a.geom.SidebarZoomRect.Empty() {
		t.Fatalf("expected SidebarZoomRect populated while zoomed")
	}
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.SidebarZoomRect.X+1, a.geom.SidebarZoomRect.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.SidebarZoomRect.X+1, a.geom.SidebarZoomRect.Y, tcell.ButtonNone, tcell.ModNone))
	a.renderNow()
	if a.state.EffectivePanelZoom() != "" {
		t.Fatalf("expected clicking SidebarZoomRect to unzoom, got %q", a.state.EffectivePanelZoom())
	}

	// 3. Drawer zoom via bare 'z', header 'zoom' button click, and Enter/focus clearing.
	a.state.FocusDockPane(state.DockFilesPaneID)
	a.renderNow()
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	a.renderNow()
	if a.state.EffectivePanelZoom() != "drawer" || a.geom.PanelZoom != "drawer" || a.geom.DrawerRect.W != 120 || !a.geom.SidebarRect.Empty() {
		t.Fatalf("expected drawer 'z' to zoom drawer full-width, got state=%q geom=%q rect=%+v sb=%+v",
			a.state.EffectivePanelZoom(), a.geom.PanelZoom, a.geom.DrawerRect, a.geom.SidebarRect)
	}
	var zoomBtn ui.ModalButtonHit
	for _, b := range a.geom.Drawer.Buttons {
		if b.ID == "zoom" {
			zoomBtn = b
			break
		}
	}
	if zoomBtn.Rect.Empty() {
		t.Fatalf("expected clickable 'zoom' button in zoomed drawer, got %+v", a.geom.Drawer.Buttons)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(zoomBtn.Rect.X+1, zoomBtn.Rect.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(zoomBtn.Rect.X+1, zoomBtn.Rect.Y, tcell.ButtonNone, tcell.ModNone))
	a.renderNow()
	if a.state.EffectivePanelZoom() != "" || a.geom.SidebarRect.Empty() {
		t.Fatalf("expected clicking drawer zoom button to unzoom and restore sidebar: pz=%q sb=%+v",
			a.state.EffectivePanelZoom(), a.geom.SidebarRect)
	}

	// 4. Control RPC pane.zoom --target sidebar|drawer|pane + StatusSnapshot.PanelZoom.
	resp := a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "pane.zoom",
		Args:    map[string]any{"target": "sidebar", "mode": "on"},
	})
	if !resp.OK {
		t.Fatalf("pane.zoom sidebar on failed: %+v", resp)
	}
	if snap := a.buildStatusSnapshot(); snap.PanelZoom != "sidebar" {
		t.Fatalf("expected StatusSnapshot.PanelZoom=sidebar, got %q", snap.PanelZoom)
	}
	resp = a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "pane.zoom",
		Args:    map[string]any{"target": "drawer", "mode": "on"},
	})
	if !resp.OK || a.state.EffectivePanelZoom() != "drawer" {
		t.Fatalf("pane.zoom drawer on failed: resp=%+v pz=%q", resp, a.state.EffectivePanelZoom())
	}
	// Focusing a pane via pane.focus clears PanelZoom cleanly.
	focusResp := a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "pane.focus",
		Args:    map[string]any{"terminal": "t1"},
	})
	if !focusResp.OK || a.state.EffectivePanelZoom() != "" || a.state.Mode != state.ModeNormal || a.state.FocusedDockPane != 0 {
		t.Fatalf("expected pane.focus to clear PanelZoom and return to ModeNormal: resp=%+v pz=%q mode=%v dock=%v",
			focusResp, a.state.EffectivePanelZoom(), a.state.Mode, a.state.FocusedDockPane)
	}
	// Invalid target returns an error.
	badResp := a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "pane.zoom",
		Args:    map[string]any{"target": "bogus", "mode": "on"},
	})
	if badResp.OK {
		t.Fatalf("expected error for invalid zoom target, got %+v", badResp)
	}

	// 5. Kitty direct graphics placements on hidden panes are deleted/suppressed while PanelZoom is active,
	//    and restored cleanly once PanelZoom is exited.
	ga, gs := newTestAppForGraphics(t, true)
	ga.state.CoreConnected = true
	ga.state.SidebarVisible = true
	ga.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	ga.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	_, p1, _ := ga.state.FindPaneByTerminal("t1")
	vt1 := attachTestPaneForGraphics(ga, p1.ID, "t1")
	t.Cleanup(func() { vt1.Close() })
	ga.renderNow()
	var tabPanes []layout.PaneRect
	for _, pr := range ga.geom.Panes {
		if !state.IsDockPaneID(pr.ID) {
			tabPanes = append(tabPanes, pr)
		}
	}
	if len(tabPanes) != 1 {
		t.Fatalf("expected 1 visible tab pane before panel zoom, got %d", len(tabPanes))
	}
	inner := tabPanes[0].Inner
	vt1.Resize(inner.W, inner.H)
	vt1.Write([]byte("\x1b[1;1H\x1b_Ga=T,i=1,f=24,s=20,v=20,C=1,z=0;AAAA\x1b\\"))
	ga.renderNow()
	if len(ga.directPlaced) != 1 {
		t.Fatalf("expected 1 direct graphics placement before panel zoom, got %d", len(ga.directPlaced))
	}
	gs.Reset()
	ga.setPanelZoom(ctx, "sidebar", "on")
	ga.renderNow()
	if !strings.Contains(gs.String(), "a=d") || len(ga.directPlaced) != 0 {
		t.Fatalf("expected panel zoom to delete & suppress direct Kitty placements: wire=%q active=%d",
			gs.String(), len(ga.directPlaced))
	}
	gs.Reset()
	ga.setPanelZoom(ctx, "sidebar", "off")
	ga.renderNow()
	if len(ga.directPlaced) != 1 || !strings.Contains(gs.String(), "a=p") {
		t.Fatalf("expected exiting panel zoom to restore direct Kitty placement: wire=%q active=%d",
			gs.String(), len(ga.directPlaced))
	}
}

func TestDragToCollapseSidebarsAndDrawersHysteresis(t *testing.T) {
	ctx := context.Background()

	// 1. Horizontal DockLeft sidebar width drag: clamps at 14 for raw 10, collapses at raw 9, restores 30.
	a, sim := newOfflineDesktopTestApp(t, 120, 32)
	a.state.SidebarVisible = true
	a.state.SidebarWidth = 30
	a.state.Drawer.Open = true
	a.state.Drawer.Width = 44
	a.renderNow()

	rx := a.geom.SidebarResizeX
	ry := a.geom.SidebarRect.Y + 3
	if rx < 0 {
		t.Fatalf("expected horizontal SidebarResizeX >= 0")
	}
	// Start drag on sidebar border.
	a.handleMouse(ctx, tcell.NewEventMouse(rx, ry, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragSidebarWidth || a.drag.preCollapseSize != 30 {
		t.Fatalf("expected dragSidebarWidth with preCollapseSize=30, got %+v", a.drag)
	}
	// Drag to x=9 -> raw nw = 10 (> 9 threshold): clamps to 14 WITHOUT collapsing.
	a.handleMouse(ctx, tcell.NewEventMouse(9, ry, tcell.Button1, tcell.ModNone))
	if !a.state.SidebarVisible || a.state.SidebarWidth != sidebarMinWidth || a.drag.kind != dragSidebarWidth {
		t.Fatalf("expected hysteresis at raw nw=10 to clamp to 14 without collapsing: vis=%v w=%d drag=%+v",
			a.state.SidebarVisible, a.state.SidebarWidth, a.drag)
	}
	// Drag to x=8 -> raw nw = 9 (<= 9 threshold): collapses, restores preCollapseSize=30, enters dragCancelled.
	a.handleMouse(ctx, tcell.NewEventMouse(8, ry, tcell.Button1, tcell.ModNone))
	if a.state.SidebarVisible || a.state.SidebarWidth != 30 || a.cfg.SidebarWidth != 30 || a.drag.kind != dragCancelled {
		t.Fatalf("expected collapse at raw nw=9 restoring width=30 and dragCancelled: vis=%v w=%d cfgW=%d drag=%+v",
			a.state.SidebarVisible, a.state.SidebarWidth, a.cfg.SidebarWidth, a.drag)
	}
	// Further held motion stays swallowed; release clears dragCancelled -> dragNone.
	a.handleMouse(ctx, tcell.NewEventMouse(4, ry, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragCancelled {
		t.Fatalf("expected held motion after collapse to remain dragCancelled, got %+v", a.drag)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(4, ry, tcell.ButtonNone, tcell.ModNone))
	if a.drag.kind != dragNone {
		t.Fatalf("expected release to reset drag to dragNone, got %+v", a.drag)
	}

	// 2. Horizontal DockRight drawer width drag: clamps at 28 for raw 21, collapses at raw 20, restores 44.
	a.state.Drawer.Open = true
	a.state.Drawer.Width = 44
	a.renderNow()
	drx := a.geom.Drawer.ResizeX
	dry := a.geom.Drawer.Rect.Y + 3
	if drx < 0 {
		t.Fatalf("expected horizontal Drawer.ResizeX >= 0")
	}
	a.handleMouse(ctx, tcell.NewEventMouse(drx, dry, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragDrawerWidth || a.drag.preCollapseSize != 44 {
		t.Fatalf("expected dragDrawerWidth with preCollapseSize=44, got %+v", a.drag)
	}
	// x=99 on w=120 -> raw nw = 21 (> 20): clamps to 28 without collapsing.
	a.handleMouse(ctx, tcell.NewEventMouse(99, dry, tcell.Button1, tcell.ModNone))
	if !a.state.Drawer.Open || a.state.Drawer.Width != drawerMinWidth || a.drag.kind != dragDrawerWidth {
		t.Fatalf("expected drawer hysteresis at raw nw=21 to clamp to 28: open=%v w=%d drag=%+v",
			a.state.Drawer.Open, a.state.Drawer.Width, a.drag)
	}
	// x=100 on w=120 -> raw nw = 20 (<= 20): collapses and restores width=44.
	a.handleMouse(ctx, tcell.NewEventMouse(100, dry, tcell.Button1, tcell.ModNone))
	if a.state.Drawer.Open || a.state.Drawer.Width != 44 || a.cfg.DrawerWidth != 44 || a.drag.kind != dragCancelled {
		t.Fatalf("expected drawer collapse at raw nw=20 restoring width=44: open=%v w=%d cfgW=%d drag=%+v",
			a.state.Drawer.Open, a.state.Drawer.Width, a.cfg.DrawerWidth, a.drag)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(100, dry, tcell.ButtonNone, tcell.ModNone))

	// 3. Vertical orientation (DockTop sidebar + DockBottom drawer): height hysteresis & collapse.
	sim.SetSize(100, 48)
	a.state.PanelOrientation = "vertical"
	a.cfg.PanelOrientation = "vertical"
	a.state.SidebarVisible = true
	a.state.SidebarHeight = 10
	a.state.Drawer.Open = true
	a.state.Drawer.Height = 14
	a.renderNow()

	if !a.geom.PanelVertical || a.geom.SidebarResizeY < 0 || a.geom.Drawer.ResizeY < 0 {
		t.Fatalf("expected vertical layout with SidebarResizeY and Drawer.ResizeY: vert=%v sbY=%d drY=%d",
			a.geom.PanelVertical, a.geom.SidebarResizeY, a.geom.Drawer.ResizeY)
	}
	// Sidebar height drag (DockTop): y=3 -> raw nh=4 (clamps to 6); y=2 -> raw nh=3 (collapses, restores 10).
	a.handleMouse(ctx, tcell.NewEventMouse(20, a.geom.SidebarResizeY, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragSidebarHeight || a.drag.preCollapseSize != 10 {
		t.Fatalf("expected dragSidebarHeight with preCollapseSize=10, got %+v", a.drag)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(20, 3, tcell.Button1, tcell.ModNone))
	if !a.state.SidebarVisible || a.state.SidebarHeight != sidebarMinHeight {
		t.Fatalf("expected sidebar height hysteresis at nh=4 to clamp to 6: vis=%v h=%d",
			a.state.SidebarVisible, a.state.SidebarHeight)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(20, 2, tcell.Button1, tcell.ModNone))
	if a.state.SidebarVisible || a.state.SidebarHeight != 10 || a.cfg.SidebarHeight != 10 || a.drag.kind != dragCancelled {
		t.Fatalf("expected sidebar height collapse at nh=3 restoring 10: vis=%v h=%d cfgH=%d drag=%+v",
			a.state.SidebarVisible, a.state.SidebarHeight, a.cfg.SidebarHeight, a.drag)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(20, 2, tcell.ButtonNone, tcell.ModNone))

	// Drawer height drag (DockBottom, bodyH=47): y=43 -> raw nh=4 (clamps to 6); y=44 -> raw nh=3 (collapses, restores 14).
	a.renderNow()
	a.handleMouse(ctx, tcell.NewEventMouse(20, a.geom.Drawer.ResizeY, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragDrawerHeight || a.drag.preCollapseSize != 14 {
		t.Fatalf("expected dragDrawerHeight with preCollapseSize=14, got %+v", a.drag)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(20, 43, tcell.Button1, tcell.ModNone))
	if !a.state.Drawer.Open || a.state.Drawer.Height != drawerMinHeight {
		t.Fatalf("expected drawer height hysteresis at nh=4 to clamp to 6: open=%v h=%d",
			a.state.Drawer.Open, a.state.Drawer.Height)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(20, 44, tcell.Button1, tcell.ModNone))
	if a.state.Drawer.Open || a.state.Drawer.Height != 14 || a.cfg.DrawerHeight != 14 || a.drag.kind != dragCancelled {
		t.Fatalf("expected drawer height collapse at nh=3 restoring 14: open=%v h=%d cfgH=%d drag=%+v",
			a.state.Drawer.Open, a.state.Drawer.Height, a.cfg.DrawerHeight, a.drag)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(20, 44, tcell.ButtonNone, tcell.ModNone))
}

func TestPanelZoomModalPrefixBindingsInvariantAndPreZoomRestore(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 32)
	a.state.Drawer.Open = true
	a.renderNow()

	checkNeverHiddenNormal := func(step string) {
		t.Helper()
		if a.state.Modal == nil && a.state.FocusedDockPane == 0 && a.state.EffectivePanelZoom() != "" && a.geom.TerminalArea.Empty() {
			t.Fatalf("%s: invariant violated: Modal==nil && FocusedDockPane==0 && PanelZoom=%q && TerminalArea empty",
				step, a.state.EffectivePanelZoom())
		}
	}

	// 1. All 8 {sidebar, drawer} x {prefix+?, prefix+ctrl+p, prefix+space, prefix+i} modal-only prefix bindings
	//    must return keyboard focus to the zoomed panel when dismissed with Esc.
	targets := []struct {
		name     string
		wantDock layout.PaneID
	}{
		{"sidebar", state.DockSpacesPaneID},
		{"drawer", state.DockFilesPaneID},
	}
	modals := []struct {
		name     string
		ev       *tcell.EventKey
		wantKind state.ModalKind
	}{
		{"help", tcell.NewEventKey(tcell.KeyRune, '?', tcell.ModNone), state.ModalHelp},
		{"palette", tcell.NewEventKey(tcell.KeyCtrlP, 0, tcell.ModCtrl), state.ModalPalette},
		{"ship_menu", tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone), state.ModalShipMenu},
		{"board", tcell.NewEventKey(tcell.KeyRune, 'i', tcell.ModNone), state.ModalBoard},
	}

	for _, tgt := range targets {
		a.setPanelZoom(ctx, tgt.name, "on")
		a.renderNow()
		for _, mc := range modals {
			step := tgt.name + "+" + mc.name
			a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
			a.handleKey(ctx, mc.ev)
			a.renderNow()
			if a.state.Modal == nil || a.state.Modal.Kind != mc.wantKind {
				t.Fatalf("%s: expected modal %v, got %+v", step, mc.wantKind, a.state.Modal)
			}
			a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
			a.renderNow()
			checkNeverHiddenNormal(step)
			if a.state.Modal != nil {
				t.Fatalf("%s: expected Esc to close modal, got %+v", step, a.state.Modal)
			}
			if a.state.EffectivePanelZoom() != tgt.name || a.state.FocusedDockPane != tgt.wantDock {
				t.Fatalf("%s: expected return to zoomed panel (%q, dock=%v), got pz=%q dock=%v",
					step, tgt.name, tgt.wantDock, a.state.EffectivePanelZoom(), a.state.FocusedDockPane)
			}
		}
		a.setPanelZoom(ctx, tgt.name, "off")
		a.renderNow()
	}

	// 2. Pane-focusing path from inside a modal (Agent Board Enter -> focusBoardEntry) while zoomed
	//    must automatically clear PanelZoom via the central invariant so the focused terminal is visible.
	for _, tgt := range targets {
		a.setPanelZoom(ctx, tgt.name, "on")
		a.renderNow()
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'i', tcell.ModNone))
		a.renderNow()
		if a.state.Modal == nil || a.state.Modal.Kind != state.ModalBoard {
			t.Fatalf("%s board open failed: %+v", tgt.name, a.state.Modal)
		}
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
		a.renderNow()
		checkNeverHiddenNormal(tgt.name + "+board_enter")
		if a.state.Modal != nil || a.state.Mode != state.ModeNormal || a.state.EffectivePanelZoom() != "" || a.geom.TerminalArea.Empty() || len(a.geom.Panes) == 0 {
			t.Fatalf("%s board Enter must unzoom and show focused terminal: modal=%+v mode=%v pz=%q term=%+v panes=%d",
				tgt.name, a.state.Modal, a.state.Mode, a.state.EffectivePanelZoom(), a.geom.TerminalArea, len(a.geom.Panes))
		}
	}

	// 3. Pre-zoom panel visibility is preserved across on/off when zooming a previously hidden panel
	//    and does not mutate cfg.SidebarVisible.
	a.state.SidebarVisible = false
	a.cfg.SidebarVisible = false
	a.state.Drawer.Open = false
	a.renderNow()

	a.setPanelZoom(ctx, "sidebar", "on")
	a.renderNow()
	if !a.state.SidebarVisible || a.cfg.SidebarVisible || a.state.EffectivePanelZoom() != "sidebar" {
		t.Fatalf("expected temporary sidebar zoom without mutating cfg: vis=%v cfg=%v pz=%q",
			a.state.SidebarVisible, a.cfg.SidebarVisible, a.state.EffectivePanelZoom())
	}
	a.setPanelZoom(ctx, "sidebar", "off")
	a.renderNow()
	if a.state.SidebarVisible || a.cfg.SidebarVisible || a.state.EffectivePanelZoom() != "" || a.state.Mode != state.ModeNormal || a.state.FocusedDockPane != 0 {
		t.Fatalf("expected unzooming previously hidden sidebar to restore hidden state and ModeNormal: vis=%v cfg=%v pz=%q mode=%v dock=%v",
			a.state.SidebarVisible, a.cfg.SidebarVisible, a.state.EffectivePanelZoom(), a.state.Mode, a.state.FocusedDockPane)
	}

	a.setPanelZoom(ctx, "drawer", "on")
	a.renderNow()
	if !a.state.Drawer.Open || a.state.EffectivePanelZoom() != "drawer" {
		t.Fatalf("expected temporary drawer zoom: open=%v pz=%q", a.state.Drawer.Open, a.state.EffectivePanelZoom())
	}
	a.setPanelZoom(ctx, "drawer", "off")
	a.renderNow()
	if a.state.Drawer.Open || a.state.EffectivePanelZoom() != "" || a.state.Mode != state.ModeNormal || a.state.FocusedDockPane != 0 {
		t.Fatalf("expected unzooming previously closed drawer to restore closed state and ModeNormal: open=%v pz=%q mode=%v dock=%v",
			a.state.Drawer.Open, a.state.EffectivePanelZoom(), a.state.Mode, a.state.FocusedDockPane)
	}

	// 4. L3 regression: Copy mode (prefix+[) and scrollback search (prefix+/) started while zoomed
	//    with a real attached PaneVT must clear PanelZoom so copy mode never runs on a hidden pane.
	a.state.SidebarVisible = true
	a.state.Drawer.Open = true
	_, p1, _ := a.state.FindPaneByTerminal("t1")
	pvt := attachTestPaneForGraphics(a, p1.ID, "t1")
	t.Cleanup(func() { pvt.Close() })
	pvt.Write([]byte("hello scrollback line\r\n"))
	a.renderNow()

	copyKeys := []struct {
		name string
		ev   *tcell.EventKey
	}{
		{"copy_mode", tcell.NewEventKey(tcell.KeyRune, '[', tcell.ModNone)},
		{"search_scrollback", tcell.NewEventKey(tcell.KeyRune, '/', tcell.ModNone)},
	}
	//    gh#79: terminal-only prefix actions (prefix+[, prefix+/) from a zoomed dock guard with a toast
	//    instead of entering copy mode on a hidden background terminal; clearing zoom + entering copy mode
	//    directly still keeps PanelZoom cleared.
	for _, tgt := range targets {
		for _, ck := range copyKeys {
			step := tgt.name + "+" + ck.name
			a.state.Toast = nil
			a.setPanelZoom(ctx, tgt.name, "on")
			a.renderNow()
			a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
			a.handleKey(ctx, ck.ev)
			a.renderNow()
			if a.state.Mode != state.ModeNormal || a.state.CopyMode != nil {
				t.Fatalf("%s: expected terminal-only guard to keep ModeNormal, got mode=%v copy=%+v", step, a.state.Mode, a.state.CopyMode)
			}
			if a.state.Toast == nil || a.state.Toast.Message != "Action requires a terminal pane" {
				t.Fatalf("%s: expected terminal-only guard toast, got %+v", step, a.state.Toast)
			}
			if a.state.EffectivePanelZoom() != tgt.name {
				t.Fatalf("%s: expected PanelZoom %q preserved on guarded action, got %q", step, tgt.name, a.state.EffectivePanelZoom())
			}
			a.setPanelZoom(ctx, tgt.name, "off")
			a.renderNow()
		}
	}
	a.enterCopyMode()
	a.renderNow()
	if a.state.Mode != state.ModeCopy || a.state.CopyMode == nil || a.state.EffectivePanelZoom() != "" {
		t.Fatalf("expected direct enterCopyMode on terminal pane to enter ModeCopy with empty PanelZoom, mode=%v pz=%q", a.state.Mode, a.state.EffectivePanelZoom())
	}
	a.exitCopyMode()
	a.renderNow()
}

// gh#69: clicking TabZoomRect toggles Zen Mode (hiding/restoring sidebars cleanly) and desktop
// ModalShipMenu item #6 opens ModalBoard via both hotkey '6' and mouse click.
func TestTabZoomRectZenModeToggleAndDesktopShipMenuBoard(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 32)
	a.state.SidebarVisible = true
	a.state.Drawer.Open = true
	a.renderNow()

	// 1. Clicking TabZoomRect enters Zen Mode (hides sidebar + drawer) and clicking again restores both.
	if a.geom.TabZoomRect.Empty() {
		t.Fatalf("expected desktop TabZoomRect populated")
	}
	zr := a.geom.TabZoomRect
	a.handleMouse(ctx, tcell.NewEventMouse(zr.X+1, zr.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(zr.X+1, zr.Y, tcell.ButtonNone, tcell.ModNone))
	a.renderNow()
	if !a.state.ZenMode || a.state.SidebarVisible || a.state.Drawer.Open {
		t.Fatalf("expected TabZoomRect click to enter Zen Mode and hide sidebars: zen=%v sb=%v dr=%v",
			a.state.ZenMode, a.state.SidebarVisible, a.state.Drawer.Open)
	}
	if a.geom.TabZoomRect.Empty() {
		t.Fatalf("expected TabZoomRect still present in Zen Mode for 1-click exit")
	}
	zr2 := a.geom.TabZoomRect
	a.handleMouse(ctx, tcell.NewEventMouse(zr2.X+1, zr2.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(zr2.X+1, zr2.Y, tcell.ButtonNone, tcell.ModNone))
	a.renderNow()
	if a.state.ZenMode || !a.state.SidebarVisible || !a.state.Drawer.Open {
		t.Fatalf("expected second TabZoomRect click to exit Zen Mode and restore sidebars: zen=%v sb=%v dr=%v",
			a.state.ZenMode, a.state.SidebarVisible, a.state.Drawer.Open)
	}

	// 2. Desktop SHIP menu hotkey '6' opens ModalBoard (Agent Board).
	a.openShipMenuModal()
	a.renderNow()
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, '6', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalBoard {
		t.Fatalf("expected desktop SHIP menu hotkey '6' to open ModalBoard, got %+v", a.state.Modal)
	}
	a.state.Modal = nil

	// 3. Desktop SHIP menu clicking row #6 (index 5 = menu:board) opens ModalBoard.
	a.openShipMenuModal()
	a.renderNow()
	if len(a.geom.Modal.Rows) < 6 {
		t.Fatalf("expected >= 6 rows in desktop ModalShipMenu, got %d", len(a.geom.Modal.Rows))
	}
	boardRow := a.geom.Modal.Rows[5].Rect
	a.handleMouse(ctx, tcell.NewEventMouse(boardRow.X+2, boardRow.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(boardRow.X+2, boardRow.Y, tcell.ButtonNone, tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalBoard {
		t.Fatalf("expected clicking desktop SHIP menu Agent Board row to open ModalBoard, got %+v", a.state.Modal)
	}
}
