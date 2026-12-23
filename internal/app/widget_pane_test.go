package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func TestWidgetPaneRenderAllKindsAndActionHits(t *testing.T) {
	a, _ := newOfflineDesktopTestApp(t, 120, 36)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	_, _, fp0 := a.state.FocusedPane()
	fp0.TerminalAddr = "t1"
	a.state.RecordLastTerminalFocused()

	kinds := []state.WidgetKind{
		state.WidgetSpaces,
		state.WidgetHerd,
		state.WidgetFiles,
		state.WidgetChanges,
		state.WidgetBoard,
	}
	for _, wk := range kinds {
		tab, wp := a.state.AddWidgetTabWithFocus(0, "", wk, true)
		if tab == nil || wp == nil {
			t.Fatalf("failed to add widget tab for %s", wk)
		}
		a.recomputeLayoutGeometry()
		a.renderNow()

		wg := a.geom.WidgetPanes[wp.ID]
		if wg == nil {
			t.Fatalf("expected WidgetPaneGeometry for %s", wk)
		}
		var sawZoom, sawMenu, sawClose bool
		for _, h := range a.geom.PaneActionHits {
			if h.PaneID != wp.ID {
				continue
			}
			switch h.Action {
			case "zoom":
				sawZoom = true
			case "menu":
				sawMenu = true
			case "close":
				sawClose = true
			}
		}
		if !sawZoom || !sawMenu || !sawClose {
			t.Fatalf("widget %s missing header action hits: zoom=%v menu=%v close=%v", wk, sawZoom, sawMenu, sawClose)
		}
	}
}

func TestWidgetPaneEscBounceBackAndSubStates(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 36)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	_, _, termPane := a.state.FocusedPane()
	termPane.TerminalAddr = "t1"
	a.state.RecordLastTerminalFocused()

	// 1. WidgetFiles: Esc dismisses filter (clearing text) first, then detail, then jumps to LastTerminalPane.
	_, wf := a.state.AddWidgetTabWithFocus(0, "", state.WidgetFiles, true)
	a.renderNow()
	a.state.Drawer.Focus = int(ui.DrawerFocusFilter)
	a.state.Drawer.Filter = "foo"
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.Drawer.Filter != "" || a.state.Drawer.Focus != int(ui.DrawerFocusList) {
		t.Fatalf("expected Esc to clear filter and leave filter focus, got focus=%d filter=%q", a.state.Drawer.Focus, a.state.Drawer.Filter)
	}
	if _, _, fp := a.state.FocusedPane(); fp == nil || fp.ID != wf.ID {
		t.Fatalf("expected focus to remain on WidgetFiles after closing filter, got %+v", fp)
	}

	a.state.Drawer.ShowDetail = true
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.Drawer.ShowDetail {
		t.Fatal("expected Esc to dismiss ShowDetail first")
	}
	if _, _, fp := a.state.FocusedPane(); fp == nil || fp.ID != wf.ID {
		t.Fatalf("expected focus to remain on WidgetFiles after closing detail, got %+v", fp)
	}

	// Root Esc bounces straight back to LastTerminalPane!
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if _, _, fp := a.state.FocusedPane(); fp == nil || fp.ID != termPane.ID {
		t.Fatalf("expected root Esc on WidgetFiles to focus termPane (%d), got %+v", termPane.ID, fp)
	}

	// 2. WidgetBoard: Esc exits search/filter first, then bounces to LastTerminalPane.
	_, wb := a.state.AddWidgetTabWithFocus(0, "", state.WidgetBoard, true)
	a.renderNow()
	a.state.WidgetBoard.SearchActive = true
	a.state.WidgetBoard.Query = "codex"
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.WidgetBoard.SearchActive {
		t.Fatal("expected Esc to close board search input first")
	}
	if _, _, fp := a.state.FocusedPane(); fp == nil || fp.ID != wb.ID {
		t.Fatalf("expected focus to remain on WidgetBoard while query non-empty, got %+v", fp)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.WidgetBoard.Query != "" {
		t.Fatalf("expected second Esc to clear board query, got %q", a.state.WidgetBoard.Query)
	}
	if _, _, fp := a.state.FocusedPane(); fp == nil || fp.ID != wb.ID {
		t.Fatalf("expected focus to remain on WidgetBoard after clearing query, got %+v", fp)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if _, _, fp := a.state.FocusedPane(); fp == nil || fp.ID != termPane.ID {
		t.Fatalf("expected root Esc on WidgetBoard to focus termPane (%d), got %+v", termPane.ID, fp)
	}

	// 3. WidgetSpaces: root Esc bounces to LastTerminalPane immediately, and sendToFocused is a no-op.
	a.state.AddWidgetTabWithFocus(0, "", state.WidgetSpaces, true)
	a.renderNow()
	if a.sendToFocused([]byte("hello")) {
		t.Fatal("sendToFocused must not send bytes to a PaneWidget")
	}
	a.enterCopyMode()
	if a.state.Mode == state.ModeCopy {
		t.Fatal("enterCopyMode must not enter copy mode on a PaneWidget")
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if _, _, fp := a.state.FocusedPane(); fp == nil || fp.ID != termPane.ID {
		t.Fatalf("expected root Esc on WidgetSpaces to focus termPane (%d), got %+v", termPane.ID, fp)
	}
}

func TestControlWidgetTabAndSplitAndValidation(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 36)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	_, _, fp0 := a.state.FocusedPane()
	fp0.TerminalAddr = "t1"

	// Valid tab.new widget (works offline because no hc terminal is spawned!).
	resp := a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "tab.new",
		Args:    map[string]any{"widget": "board", "focus": true},
	})
	if !resp.OK {
		t.Fatalf("expected tab.new widget to succeed, got error=%q", resp.Error)
	}
	raw, _ := json.Marshal(resp.Data)
	if !strings.Contains(string(raw), `"widget":"board"`) {
		t.Fatalf("expected widget=board in response, got %s", raw)
	}

	// Valid pane.split widget.
	resp = a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "pane.split",
		Args:    map[string]any{"direction": "vertical", "widget": "changes", "focus": false},
	})
	if !resp.OK {
		t.Fatalf("expected pane.split widget to succeed, got error=%q", resp.Error)
	}
	_, curTab, _ := a.state.FocusedPane()
	if curTab == nil || curTab.Layout.PaneCount() != 2 {
		t.Fatalf("expected 2 panes in board+changes tab, got %+v", curTab)
	}

	// Invalid widget rejected.
	resp = a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "pane.split",
		Args:    map[string]any{"direction": "vertical", "widget": "nope"},
	})
	if resp.OK || !strings.Contains(resp.Error, "invalid widget") {
		t.Fatalf("expected invalid widget error, got %+v", resp)
	}

	// Mutually exclusive args rejected.
	resp = a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "tab.new",
		Args:    map[string]any{"widget": "files", "argv": []any{"nvim"}},
	})
	if resp.OK || !strings.Contains(resp.Error, "cannot be combined") {
		t.Fatalf("expected mutual-exclusion error, got %+v", resp)
	}

	// captureTabPanes preserves Widget entries.
	ws := a.state.CurrentWorkspace()
	captured := a.captureTabPanes(ws, curTab)
	if len(captured) != 2 || captured[0].Widget != "board" || captured[1].Widget != "changes" {
		t.Fatalf("expected captured board+changes recipe panes, got %+v", captured)
	}

	// Zoom action button on widget pane toggles Tab.Zoomed cleanly.
	a.renderNow()
	var zoomHit *ui.PaneActionHit
	for i := range a.geom.PaneActionHits {
		if a.geom.PaneActionHits[i].Action == "zoom" {
			zoomHit = &a.geom.PaneActionHits[i]
			break
		}
	}
	if zoomHit == nil {
		t.Fatal("expected zoom action hit on widget pane")
	}
	a.handlePaneActionClick(ctx, *zoomHit)
	if !curTab.Zoomed {
		t.Fatal("expected clicking zoom button on widget pane to zoom tab")
	}
	_ = layout.SplitVertical
}

func TestLauncherOpensWidgetTabAndSplitOffline(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 36)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	_, _, fp0 := a.state.FocusedPane()
	fp0.TerminalAddr = "t1"

	item := state.LauncherItem{
		Kind:      "widget",
		Key:       "widget:files",
		Name:      "Files",
		Installed: true,
	}
	a.launchItem(ctx, item, "split-v", "", "")
	_, tab, fp := a.state.FocusedPane()
	if tab == nil || tab.Layout.PaneCount() != 2 || fp == nil || !fp.IsWidget() || fp.Widget != state.WidgetFiles {
		t.Fatalf("expected focused WidgetFiles split from launcher, got tab=%+v pane=%+v", tab, fp)
	}
	a.launchItem(ctx, state.LauncherItem{Kind: "widget", Key: "widget:herd", Name: "Herd", Installed: true}, "tab", "", "")
	if len(a.state.Workspaces[0].Tabs) != 2 {
		t.Fatalf("expected second tab from launcher widget, got %d", len(a.state.Workspaces[0].Tabs))
	}
}

func TestLaunchRecipeWithWidgetPane(t *testing.T) {
	// Ensure widget panes do not consume --task prompts in preflight.
	rec := config.RecipeConfig{
		Name: "w-only",
		Tabs: []config.RecipeTabConfig{{Panes: []config.RecipePaneConfig{{Widget: "board"}}}},
	}
	if _, err := preflightRecipe(rec, "do something"); err == nil {
		t.Fatal("expected preflightRecipe to reject --task when recipe has only widget panes")
	}
	if _, err := preflightRecipe(rec, ""); err != nil {
		t.Fatalf("expected widget-only recipe without --task to pass preflight, got %v", err)
	}
}

func TestWidgetPaneReviewRegressions(t *testing.T) {
	ctx := context.Background()
	a, _ := newOfflineDesktopTestApp(t, 120, 36)
	subDir := t.TempDir() + "/sub"
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: subDir}
	_, _, termPane := a.state.FocusedPane()
	termPane.TerminalAddr = "t1"
	termPane.LastKnownCwd = subDir
	a.state.RecordLastTerminalFocused()

	// M2: drawerTarget stays anchored to the terminal's live cwd when focusing a WidgetFiles split.
	wf := a.state.SplitWidgetPaneWithFocus(0, 0, termPane.ID, layout.SplitVertical, state.WidgetFiles, true)
	wf.LastKnownCwd = "/stale/snapshot"
	if gotRoot, _ := a.drawerTarget(); gotRoot != subDir {
		t.Fatalf("M2: expected drawerTarget to follow terminal live cwd %q, got %q", subDir, gotRoot)
	}

	// M1: targetTerminalPane and openPutFileModal resolve to LastTerminalPane, never the widget pane.
	loc, tp, ok := a.targetTerminalPane()
	if !ok || tp == nil || tp.ID != termPane.ID || loc.PaneID != termPane.ID {
		t.Fatalf("M1: expected targetTerminalPane to resolve termPane (%d), got ok=%v tp=%+v", termPane.ID, ok, tp)
	}
	a.openPutFileModal()
	if a.state.Modal == nil || a.state.Modal.TargetPane != termPane.ID || a.state.Modal.TargetAddr != "t1" {
		t.Fatalf("M1: expected openPutFileModal to target termPane/t1, got %+v", a.state.Modal)
	}
	a.state.Modal = nil

	// L3: recomputeLayoutGeometry preserves WidgetPanes and PaneActionHits when Panes are unchanged.
	a.renderNow()
	if a.geom.WidgetPanes[wf.ID] == nil || len(a.geom.PaneActionHits) == 0 {
		t.Fatal("L3: expected WidgetPanes and PaneActionHits populated after renderNow")
	}
	a.recomputeLayoutGeometry()
	if a.geom.WidgetPanes[wf.ID] == nil || len(a.geom.PaneActionHits) == 0 {
		t.Fatalf("L3: expected WidgetPanes and PaneActionHits preserved across recomputeLayoutGeometry, got wp=%v hits=%d",
			a.geom.WidgetPanes[wf.ID], len(a.geom.PaneActionHits))
	}

	// L2: direct binding (alt+h) executes while a non-text widget pane is focused.
	a.cfg.Keys.FocusPaneLeft = []string{"prefix+h", "alt+h"}
	km, warns := config.BuildKeymap(a.cfg.Keys)
	if len(warns) > 0 {
		t.Fatalf("BuildKeymap warnings: %v", warns)
	}
	a.keymap = km
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'h', tcell.ModAlt))
	if _, _, fp := a.state.FocusedPane(); fp == nil || fp.ID != termPane.ID {
		t.Fatalf("L2: expected alt+h direct binding to move focus left to termPane (%d), got %+v", termPane.ID, fp)
	}

	// N3: resolveTerminalTarget rejects widget pane IDs with an explicit error.
	if _, err := a.resolveTerminalTarget(map[string]any{"terminal": fmt.Sprintf("p%d", wf.ID)}, false, nil); err == nil || !strings.Contains(err.Error(), "widget") {
		t.Fatalf("N3: expected explicit widget error from resolveTerminalTarget, got %v", err)
	}

	// N3: ActionKeepToggle on a focused widget sets an error toast without panicking or calling hc with "".
	a.state.FocusLocation(state.PaneLocation{WorkspaceIdx: 0, TabIdx: 0, PaneID: wf.ID})
	a.executeBinding(ctx, config.Binding{Action: config.ActionKeepToggle})
	if a.state.Toast == nil || a.state.Toast.Message != "Action requires a terminal pane" {
		t.Fatalf("N3: expected terminal-only guard toast from ActionKeepToggle, got %+v", a.state.Toast)
	}

	// M4 + L4: switching from workspace A (terminal focused) back to workspace B (widget focused)
	// must keep targetTerminalPane() and root Esc scoped to workspace B's terminal.
	bDir := t.TempDir()
	a.state.Terminals["tB"] = &hc.Terminal{Address: "tB", State: "live", Cwd: bDir}
	_, _, termB := a.state.AddWorkspace("wsB", bDir, "", "tB")
	a.state.RecordLastTerminalFocused()
	wB := a.state.SplitWidgetPaneWithFocus(1, 0, termB.ID, layout.SplitVertical, state.WidgetChanges, true)
	// Bounce to ws0 (focusing terminal t1) and back to ws1 (widget wB stays focused).
	a.state.SwitchWorkspace(0)
	a.state.FocusLocation(state.PaneLocation{WorkspaceIdx: 0, TabIdx: 0, PaneID: termPane.ID, TerminalAddr: "t1"})
	a.state.SwitchWorkspace(1)
	if _, _, fp := a.state.FocusedPane(); fp == nil || fp.ID != wB.ID {
		t.Fatalf("expected wB focused in wsB, got %+v", fp)
	}
	locB, tpB, okB := a.targetTerminalPane()
	if !okB || tpB == nil || tpB.ID != termB.ID || locB.WorkspaceIdx != 1 {
		t.Fatalf("M4: expected targetTerminalPane in wsB to return termB (%d), got ok=%v loc=%+v tp=%+v", termB.ID, okB, locB, tpB)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.ActiveWorkspace != 1 {
		t.Fatalf("L4: expected Esc from wsB widget to stay in wsB (1), got ws=%d", a.state.ActiveWorkspace)
	}
	if _, _, fp := a.state.FocusedPane(); fp == nil || fp.ID != termB.ID {
		t.Fatalf("L4: expected Esc from wsB widget to focus termB (%d), got %+v", termB.ID, fp)
	}

	// M4: widget-only workspace with no terminal returns !ok and toasts "No terminal in this workspace".
	_, _, wOnly := a.state.AddWorkspace("wsW", t.TempDir(), "", "")
	wOnly.Kind = state.PaneWidget
	wOnly.Widget = state.WidgetChanges
	wOnly.TerminalAddr = ""
	if _, _, ok := a.targetTerminalPane(); ok {
		t.Fatal("M4: expected targetTerminalPane to return false in widget-only workspace")
	}
	a.state.Drawer.Tab = int(ui.DrawerTabChanges)
	a.state.Drawer.Repo = workspace.GitRepoInfo{Files: []workspace.ChangedFile{{Path: "x.go"}}}
	a.state.Drawer.ChangeSelected = 0
	a.state.Drawer.ShowDetail = false
	a.insertDrawerAgentRef(ctx)
	if a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "No terminal in this workspace") {
		t.Fatalf("M4: expected 'No terminal in this workspace' toast, got %+v", a.state.Toast)
	}
}

func TestBoardModalWideThresholdPreserved(t *testing.T) {
	// L1: ModalBoard must stay wide (column header below summary+rule row) at 84 and 85 cols, narrow at 83 cols.
	col0Y := func(w int) int {
		a, _ := newOfflineDesktopTestApp(t, w, 24)
		a.openBoardModal()
		a.renderNow()
		for _, b := range a.geom.Modal.Buttons {
			if b.ID == "board:col:0" {
				return b.Rect.Y
			}
		}
		t.Fatalf("missing board:col:0 button at width %d", w)
		return -1
	}
	y83 := col0Y(83)
	y84 := col0Y(84)
	y85 := col0Y(85)
	if y84 <= y83 {
		t.Fatalf("L1: expected wide board modal at 84 cols (y84=%d > y83=%d)", y84, y83)
	}
	if y85 != y84 {
		t.Fatalf("L1: expected wide board modal at 85 cols (y85=%d == y84=%d)", y85, y84)
	}
}
