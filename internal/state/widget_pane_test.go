package state

import (
	"encoding/json"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
)

func TestEffectiveDocName(t *testing.T) {
	t.Setenv("SHIP_DOC_NAME", "")
	if got := EffectiveDocName(); got != DocName {
		t.Fatalf("expected default %q, got %q", DocName, got)
	}
	t.Setenv("SHIP_DOC_NAME", "  ship-herdr-v04  ")
	if got := EffectiveDocName(); got != "ship-herdr-v04" {
		t.Fatalf("expected trimmed override %q, got %q", "ship-herdr-v04", got)
	}
}

func TestPersistenceSchemaV1AndV2WidgetPanes(t *testing.T) {
	// 1. SchemaVersion 1 (0.3.x) migrates losslessly with empty Kind defaulting to PaneTerminal.
	v1Raw := json.RawMessage(`{
		"schema_version": 1,
		"active_workspace": 0,
		"sidebar_visible": true,
		"sidebar_width": 30,
		"sidebar_split_ratio": 0.45,
		"workspaces": [{
			"id": "ws-1",
			"name": "repo",
			"cwd": "/srv/repo",
			"active_tab": 0,
			"tabs": [{
				"id": "tab-1",
				"name": "main",
				"layout": {"root": {"pane": 1}, "focus": 1},
				"panes": [{"id": 1, "terminal_addr": "t1"}]
			}]
		}]
	}`)
	st := NewAppState()
	live := []hc.Terminal{{Address: "t1", State: "live", Cwd: "/srv/repo"}}
	st.RestoreAndReconcile(v1Raw, live)
	if len(st.Workspaces) != 1 || len(st.Workspaces[0].Tabs) != 1 {
		t.Fatalf("expected v1 workspace/tab restored, got %d workspaces", len(st.Workspaces))
	}
	p1 := st.Workspaces[0].Tabs[0].Panes[1]
	if p1 == nil || !p1.IsTerminal() || p1.TerminalAddr != "t1" {
		t.Fatalf("expected v1 pane to default to terminal t1, got %+v", p1)
	}

	// 2. Add a WidgetChanges split and a WidgetBoard tab, export as SchemaVersion 2, and round-trip.
	wpSplit := st.SplitWidgetPaneWithFocus(0, 0, p1.ID, layout.SplitVertical, WidgetChanges, false)
	if wpSplit == nil || !wpSplit.IsWidget() || wpSplit.Widget != WidgetChanges {
		t.Fatalf("expected widget changes split, got %+v", wpSplit)
	}
	btab, bpane := st.AddWidgetTabWithFocus(0, "", WidgetBoard, false)
	if btab == nil || bpane == nil || !bpane.IsWidget() || bpane.Widget != WidgetBoard {
		t.Fatalf("expected widget board tab, got tab=%+v pane=%+v", btab, bpane)
	}
	if got := st.TabDisplayName(btab); got != "Board" {
		t.Fatalf("expected widget tab display name %q, got %q", "Board", got)
	}

	exported := st.ExportDoc()
	if exported.SchemaVersion != 1 {
		t.Fatalf("expected backward-compatible SchemaVersion 1, got %d", exported.SchemaVersion)
	}
	rawV1WithWidgets, err := json.Marshal(exported)
	if err != nil {
		t.Fatalf("marshal v1 with widgets: %v", err)
	}

	// Restore v1 doc containing widgets with NO live terminals: terminal pane is pruned, both PaneWidget leaves survive!
	st2 := NewAppState()
	st2.RestoreAndReconcile(rawV1WithWidgets, nil)
	if len(st2.Workspaces) != 1 || len(st2.Workspaces[0].Tabs) != 2 {
		t.Fatalf("expected both widget tabs preserved with no live terminals, got ws=%d tabs=%d",
			len(st2.Workspaces), len(st2.Workspaces[0].Tabs))
	}
	if got := st2.Workspaces[0].Tabs[0].Layout.PaneCount(); got != 1 {
		t.Fatalf("expected only widget split kept in tab 0, got %d panes", got)
	}
	kept := st2.Workspaces[0].Tabs[0].Panes[wpSplit.ID]
	if kept == nil || !kept.IsWidget() || kept.Widget != WidgetChanges || kept.TerminalAddr != "" {
		t.Fatalf("expected kept WidgetChanges pane, got %+v", kept)
	}

	// Reader must still accept SchemaVersion 2 losslessly.
	v2Doc := exported
	v2Doc.SchemaVersion = 2
	rawV2, err := json.Marshal(v2Doc)
	if err != nil {
		t.Fatalf("marshal v2: %v", err)
	}
	stV2 := NewAppState()
	stV2.RestoreAndReconcile(rawV2, nil)
	if len(stV2.Workspaces) != 1 || len(stV2.Workspaces[0].Tabs) != 2 {
		t.Fatalf("expected SchemaVersion 2 reader compatibility, got ws=%d tabs=%d",
			len(stV2.Workspaces), len(stV2.Workspaces[0].Tabs))
	}

	// 3. ReconcileAfterReconnect never prunes PaneWidget leaves.
	changed := st2.ReconcileAfterReconnect(nil, nil)
	_ = changed
	if len(st2.Workspaces) != 1 || len(st2.Workspaces[0].Tabs) != 2 {
		t.Fatalf("ReconcileAfterReconnect must preserve PaneWidget tabs, got ws=%d", len(st2.Workspaces))
	}

	// 4. Unknown widget kind in persisted doc is dropped cleanly.
	badRaw := json.RawMessage(`{
		"schema_version": 2,
		"active_workspace": 0,
		"workspaces": [{
			"id": "ws-1", "name": "repo", "cwd": "/srv/repo", "active_tab": 0,
			"tabs": [{
				"id": "tab-1", "name": "bad",
				"layout": {"root": {"pane": 1}, "focus": 1},
				"panes": [{"id": 1, "kind": "widget", "widget": "nonexistent"}]
			}]
		}]
	}`)
	st3 := NewAppState()
	st3.RestoreAndReconcile(badRaw, nil)
	if len(st3.Workspaces) != 0 {
		t.Fatalf("expected unknown widget pane dropped, got %d workspaces", len(st3.Workspaces))
	}
}

func TestPruneHerdrAppClosedTabsProtectsWidgetPanes(t *testing.T) {
	st := NewAppState()
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	ws, tab, p1 := st.AddWorkspace("repo", "/srv/repo", "", "t1")
	ws.SourceSpaceID = "sp-1"
	tab.SourceTabID = "tb-1"
	tab.HerdrAppName = strPtr("dev")
	wp := st.SplitWidgetPaneWithFocus(0, 0, p1.ID, layout.SplitVertical, WidgetFiles, false)
	if wp == nil {
		t.Fatal("expected widget split")
	}

	// herdr-app doc still has tb-1, but drops t1 from its layout: wp must survive!
	haDoc := json.RawMessage(`{"spaces":[{"id":"sp-1","name":"repo","folder":"/srv/repo","tabs":[{"id":"tb-1","name":"dev","root":{"id":"n1","type":"block","content":{"terminal":"t99"}}}]}]}`)
	disposed := st.PruneHerdrAppClosedTabs("", haDoc)
	if len(disposed) != 0 {
		t.Fatalf("expected no panes pruned when t1 is live and wp is widget, got %v", disposed)
	}
	if tab.Panes[wp.ID] == nil || !tab.Panes[wp.ID].IsWidget() {
		t.Fatalf("expected widget pane preserved after PruneHerdrAppClosedTabs")
	}

	// Even when t1 dies, wp survives.
	delete(st.Terminals, "t1")
	disposed = st.PruneHerdrAppClosedTabs("", haDoc)
	if len(disposed) != 1 || disposed[0] != p1.ID {
		t.Fatalf("expected only dead terminal pane pruned, got %v", disposed)
	}
	if tab.Panes[wp.ID] == nil || !tab.Panes[wp.ID].IsWidget() {
		t.Fatalf("expected widget pane preserved when sibling terminal dies")
	}

	// Add another terminal tab so workspace has 2 tabs, then drop tb-1 from herdr-app:
	// tab containing wp must NOT be closed (its dead/closed terminal sibling is pruned, keeping wp).
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/repo"}
	st.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/repo"}
	_, p3 := st.AddTab(0, "mixed", "t3")
	ws.Tabs[1].SourceTabID = "tb-mixed"
	ws.Tabs[1].HerdrAppName = strPtr("mixed")
	wpMixed := st.SplitWidgetPaneWithFocus(0, 1, p3.ID, layout.SplitVertical, WidgetHerd, false)
	st.AddTab(0, "other", "t2")
	haDropped := json.RawMessage(`{"spaces":[{"id":"sp-1","name":"repo","folder":"/srv/repo","tabs":[]}]}`)
	st.PruneHerdrAppClosedTabs("", haDropped)
	if len(ws.Tabs) != 3 {
		t.Fatalf("expected tabs containing widget panes not to be closed, got %d tabs", len(ws.Tabs))
	}
	if ws.Tabs[1].Panes[p3.ID] != nil || ws.Tabs[1].Panes[wpMixed.ID] == nil {
		t.Fatalf("expected terminal sibling pruned and widget kept in dropped mixed tab, got panes=%+v", ws.Tabs[1].Panes)
	}
}

func TestLastTerminalPaneTrackingAndBounceBack(t *testing.T) {
	st := NewAppState()
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/repo"}
	_, tab, p1 := st.AddWorkspace("repo", "/srv/repo", "", "t1")
	st.RecordLastTerminalFocused()
	p2 := st.SplitPaneWithFocus(0, 0, p1.ID, layout.SplitVertical, "t2", true)

	// Open a widget tab (stealing focus) and a second widget split (stealing focus again).
	_, wp1 := st.AddWidgetTabWithFocus(0, "", WidgetFiles, true)
	wp2 := st.SplitWidgetPaneWithFocus(0, 1, wp1.ID, layout.SplitVertical, WidgetBoard, true)
	if wp2 == nil {
		t.Fatal("expected second widget split")
	}
	if st.LastTerminalPane == nil || st.LastTerminalPane.PaneID != p2.ID {
		t.Fatalf("expected LastTerminalPane to stay on p2 (%d), got %+v", p2.ID, st.LastTerminalPane)
	}
	if !st.FocusLastTerminalPane() {
		t.Fatal("expected FocusLastTerminalPane to succeed")
	}
	_, curTab, curPane := st.FocusedPane()
	if curTab != tab || curPane == nil || curPane.ID != p2.ID {
		t.Fatalf("expected focus restored to p2 (%d), got tab=%v pane=%+v", p2.ID, curTab, curPane)
	}

	// Empty-addr FindPaneByTerminal must not match widget panes.
	if _, _, ok := st.FindPaneByTerminal(""); ok {
		t.Fatal("FindPaneByTerminal(\"\") must return false")
	}
}

func TestBuildLSSnapshotAndLauncherIncludeWidgets(t *testing.T) {
	st := NewAppState()
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	_, _, p1 := st.AddWorkspace("repo", "/srv/repo", "", "t1")
	st.SplitWidgetPaneWithFocus(0, 0, p1.ID, layout.SplitVertical, WidgetSpaces, false)

	snap := st.BuildLSSnapshot(true)
	if len(snap.Workspaces) != 1 || len(snap.Workspaces[0].Tabs) != 1 || len(snap.Workspaces[0].Tabs[0].Panes) != 2 {
		t.Fatalf("expected 2 panes in ls snapshot, got %+v", snap)
	}
	foundWidget := false
	for _, pv := range snap.Workspaces[0].Tabs[0].Panes {
		if pv.Kind == string(PaneWidget) && pv.Widget == string(WidgetSpaces) && pv.Terminal == "" {
			foundWidget = true
		}
	}
	if !foundWidget {
		t.Fatalf("expected PaneWidget in ls snapshot, got %+v", snap.Workspaces[0].Tabs[0].Panes)
	}

	items := st.BuildLauncherItems(nil, "widget")
	if len(items) != 5 {
		t.Fatalf("expected 5 widget launcher items, got %d: %+v", len(items), items)
	}
}
