package state

import (
	"encoding/json"
	"testing"

	"github.com/herdrdev/ship-herdr/internal/hc"
	"github.com/herdrdev/ship-herdr/internal/layout"
)

func TestWorkspaceTabPaneLifecycleAndPersistence(t *testing.T) {
	st := NewAppState()
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/app", Status: &hc.Status{State: "working"}}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/app", Status: &hc.Status{State: "blocked", Message: "approve?"}}
	st.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/web", Status: &hc.Status{State: "done"}}

	st.AddWorkspace("app", "/srv/app", "", "t1")
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")
	if p2 == nil {
		t.Fatalf("split failed")
	}
	st.AddWorkspace("web", "/srv/web", "", "t3")

	// Blocked agent t2 should sort first in AgentEntries.
	agents := st.AgentEntries()
	if len(agents) != 3 {
		t.Fatalf("expected 3 agents, got %d", len(agents))
	}
	if agents[0].TerminalAddr != "t2" || agents[0].Status != "blocked" {
		t.Fatalf("expected t2 (blocked) first, got %+v", agents[0])
	}

	// Fuzzy navigator finds panes and workspaces.
	items := st.BuildNavigatorItems("approve")
	if len(items) != 1 || items[0].TerminalAddr != "t2" {
		t.Fatalf("expected navigator match on t2, got %+v", items)
	}

	// Export and reconcile: drop t2 (finished/dead), keep t1 & t3, adopt new live orphan t4.
	doc := st.ExportDoc()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal doc: %v", err)
	}

	st2 := NewAppState()
	st2.RestoreAndReconcile(raw, []hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/srv/app", CreatedMs: 1},
		{Address: "t3", State: "live", Cwd: "/srv/web", CreatedMs: 2},
		{Address: "t4", State: "live", Cwd: "/srv/orphan", CreatedMs: 3},
	})
	if len(st2.Workspaces) != 3 {
		t.Fatalf("expected 3 workspaces after reconcile (app, web, orphan), got %d", len(st2.Workspaces))
	}
	if _, _, ok := st2.FindPaneByTerminal("t2"); ok {
		t.Fatalf("dead terminal t2 should have been pruned")
	}
	if _, _, ok := st2.FindPaneByTerminal("t4"); !ok {
		t.Fatalf("live orphan terminal t4 should have been adopted")
	}
}

func TestHerdrAppInheritanceAndLiveSync(t *testing.T) {
	localDoc := json.RawMessage(`{
		"spaces": [
			{
				"id": "sp1",
				"name": "Core API",
				"folder": "/srv/api",
				"tabs": [
					{
						"id": "tb1",
						"name": "Auth Fix",
						"root": {
							"id": "r1",
							"type": "row",
							"children": [
								{"id": "b1", "type": "block", "size": {"weight": 2}, "content": {"terminal": "t1"}},
								{"id": "b2", "type": "block", "size": {"weight": 1}, "content": {"terminal": "t2"}}
							]
						}
					},
					{
						"id": "tb2",
						"name": "",
						"root": {"id": "b3", "type": "block", "content": {"terminal": "t3"}}
					}
				]
			}
		]
	}`)
	remoteDoc := json.RawMessage(`{
		"spaces": [
			{
				"id": "sp9",
				"name": "Prod Box",
				"folder": "/opt/prod",
				"tabs": [
					{
						"id": "tb9",
						"name": "Deploy",
						"root": {"id": "b9", "type": "block", "content": {"terminal": "t1"}}
					}
				]
			}
		]
	}`)

	live := []hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/srv/api", Status: &hc.Status{State: "working", App: "claude"}, Title: "⠋ Fix OAuth"},
		{Address: "t2", State: "live", Cwd: "/srv/api", Argv: []string{"/bin/bash"}},
		{Address: "t3", State: "live", Cwd: "/srv/api", Status: &hc.Status{State: "done", App: "codex"}, Title: "⠋ Refactor billing"},
		{Address: "vps/t1", State: "live", Cwd: "/opt/prod", Argv: []string{"zsh"}},
	}

	st := NewAppState()
	st.RestoreAndReconcileWithHerdrApp(nil, map[string]json.RawMessage{
		"":    localDoc,
		"vps": remoteDoc,
	}, live)

	if len(st.Workspaces) != 2 {
		t.Fatalf("expected 2 workspaces, got %d", len(st.Workspaces))
	}
	ws0 := st.Workspaces[0]
	if ws0.Name != "Core API" || ws0.SourceSpaceID != "sp1" {
		t.Fatalf("unexpected ws0: %+v", ws0)
	}
	if len(ws0.Tabs) != 2 {
		t.Fatalf("expected 2 tabs in ws0, got %d", len(ws0.Tabs))
	}
	if got := st.TabDisplayName(ws0.Tabs[0]); got != "Auth Fix" {
		t.Fatalf("expected inherited tab name 'Auth Fix', got %q", got)
	}
	if ws0.Tabs[0].Layout.PaneCount() != 2 {
		t.Fatalf("expected 2-pane split layout in tab 0, got %d", ws0.Tabs[0].Layout.PaneCount())
	}
	if ratio := ws0.Tabs[0].Layout.Root.Ratio; ratio < 0.65 || ratio > 0.68 {
		t.Fatalf("expected ~2/3 split ratio from weights 2:1, got %f", ratio)
	}
	if got := st.TabDisplayName(ws0.Tabs[1]); got != "Refactor billing" {
		t.Fatalf("expected dynamic agent title 'Refactor billing', got %q", got)
	}

	ws1 := st.Workspaces[1]
	if ws1.Name != "Prod Box" || ws1.Machine != "vps" || st.TabDisplayName(ws1.Tabs[0]) != "Deploy" {
		t.Fatalf("unexpected remote workspace: name=%q machine=%q tab=%q", ws1.Name, ws1.Machine, st.TabDisplayName(ws1.Tabs[0]))
	}

	// Live doc rename from herdr-app updates space & tab names without losing focus.
	renamedLocal := json.RawMessage(`{
		"spaces": [
			{
				"id": "sp1",
				"name": "Backend",
				"folder": "/srv/api",
				"tabs": [
					{"id": "tb1", "name": "OAuth2", "root": {"id": "b1", "type": "block", "content": {"terminal": "t1"}}},
					{"id": "tb2", "name": "", "root": {"id": "b3", "type": "block", "content": {"terminal": "t3"}}}
				]
			}
		]
	}`)
	if !st.SyncHerdrAppNames("", renamedLocal) {
		t.Fatalf("expected SyncHerdrAppNames to report changes")
	}
	if ws0.Name != "Backend" || st.TabDisplayName(ws0.Tabs[0]) != "OAuth2" {
		t.Fatalf("expected live rename Backend / OAuth2, got %q / %q", ws0.Name, st.TabDisplayName(ws0.Tabs[0]))
	}

	// Clearing tab name in herdr-app reverts tab to dynamic agent title inheritance.
	clearedLocal := json.RawMessage(`{
		"spaces": [
			{
				"id": "sp1",
				"name": "Backend",
				"folder": "/srv/api",
				"tabs": [
					{"id": "tb1", "name": "", "root": {"id": "b1", "type": "block", "content": {"terminal": "t1"}}},
					{"id": "tb2", "name": "", "root": {"id": "b3", "type": "block", "content": {"terminal": "t3"}}}
				]
			}
		]
	}`)
	if !st.SyncHerdrAppNames("", clearedLocal) {
		t.Fatalf("expected SyncHerdrAppNames to report cleared tab name")
	}
	if ws0.Tabs[0].CustomName || st.TabDisplayName(ws0.Tabs[0]) != "Fix OAuth" {
		t.Fatalf("expected cleared tab to inherit live agent title 'Fix OAuth', got custom=%v display=%q", ws0.Tabs[0].CustomName, st.TabDisplayName(ws0.Tabs[0]))
	}
}

func TestLegacyShipDocUpgradesTabNamesAndLabels(t *testing.T) {
	// Simulate an older ship-herdr doc that stored hardcoded "main" and "tab-2".
	legacyShipDoc := json.RawMessage(`{
		"schema_version": 1,
		"active_workspace": 0,
		"sidebar_visible": true,
		"sidebar_width": 28,
		"sidebar_split_ratio": 0.45,
		"workspaces": [
			{
				"id": "ws-1",
				"name": "app",
				"cwd": "/srv/app",
				"active_tab": 0,
				"tabs": [
					{
						"id": "tab-1",
						"name": "main",
						"layout": {"Root": {"Pane": 1}, "Focus": 1},
						"panes": [{"id": 1, "terminal_addr": "t1", "last_known_cwd": "/srv/app"}]
					},
					{
						"id": "tab-2",
						"name": "tab-2",
						"layout": {"Root": {"Pane": 2}, "Focus": 2},
						"panes": [{"id": 2, "terminal_addr": "t2", "last_known_cwd": "/srv/app"}]
					}
				]
			}
		]
	}`)
	herdrAppDoc := json.RawMessage(`{
		"spaces": [
			{
				"id": "sp-app",
				"name": "Main App",
				"folder": "/srv/app",
				"tabs": [
					{"id": "tb-design", "name": "Design Review", "root": {"id": "p1", "type": "block", "content": {"terminal": "t1"}}}
				]
			}
		]
	}`)

	live := []hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/srv/app", Status: &hc.Status{State: "working", App: "claude"}},
		{Address: "t2", State: "live", Cwd: "/srv/app", Labels: map[string]string{"where": "Main App / Monitoring"}},
		{Address: "t3", State: "live", Cwd: "/srv/ops", Labels: map[string]string{"herdr.space": "sp-ops", "herdr.tab": "tb-ops", "where": "Ops / 1"}, Status: &hc.Status{State: "idle", App: "gemini"}},
		{Address: "t4", State: "live", Cwd: "/srv/ops", Labels: map[string]string{"herdr.space": "sp-ops", "herdr.tab": "tb-ops"}, Argv: []string{"zsh"}},
	}

	st := NewAppState()
	st.RestoreAndReconcileWithHerdrApp(legacyShipDoc, map[string]json.RawMessage{"": herdrAppDoc}, live)

	if len(st.Workspaces) != 2 {
		t.Fatalf("expected 2 workspaces, got %d", len(st.Workspaces))
	}
	ws0 := st.Workspaces[0]
	if ws0.Name != "Main App" || ws0.SourceSpaceID != "sp-app" {
		t.Fatalf("expected legacy workspace upgraded to 'Main App' (sp-app), got %q (%q)", ws0.Name, ws0.SourceSpaceID)
	}
	if got := st.TabDisplayName(ws0.Tabs[0]); got != "Design Review" {
		t.Fatalf("expected legacy 'main' tab to inherit 'Design Review', got %q", got)
	}
	if ws0.Tabs[0].SourceTabID != "tb-design" {
		t.Fatalf("expected upgraded SourceTabID 'tb-design', got %q", ws0.Tabs[0].SourceTabID)
	}
	if got := st.TabDisplayName(ws0.Tabs[1]); got != "Monitoring" {
		t.Fatalf("expected legacy 'tab-2' to inherit 'Monitoring' from where label, got %q", got)
	}

	ws1 := st.Workspaces[1]
	if ws1.Name != "Ops" {
		t.Fatalf("expected orphan workspace name 'Ops' from where label, got %q", ws1.Name)
	}
	if len(ws1.Tabs) != 1 || ws1.Tabs[0].Layout.PaneCount() != 2 {
		t.Fatalf("expected t3 and t4 sharing herdr.tab to split into 1 tab with 2 panes, got tabs=%d panes=%d", len(ws1.Tabs), ws1.Tabs[0].Layout.PaneCount())
	}
	// Numeric "1" in "Ops / 1" should be ignored so Gemini's program name is inherited.
	if got := st.TabDisplayName(ws1.Tabs[0]); got != "Gemini" {
		t.Fatalf("expected dynamic agent name 'Gemini', got %q", got)
	}
}

func TestTabDisplayNameDynamicAndExplicitRename(t *testing.T) {
	st := NewAppState()
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Cwd:     "/srv/app",
		Status:  &hc.Status{State: "working", App: "claude"},
		Title:   "~/srv/app",
	}
	_, tab, _ := st.AddWorkspace("app", "/srv/app", "", "t1")

	// Path title is not telling -> falls back to resolved program name.
	if got := st.TabDisplayName(tab); got != "Claude Code" {
		t.Fatalf("expected 'Claude Code' for path title, got %q", got)
	}

	// Telling OSC title with spinner prefix is cleaned and inherited.
	st.Terminals["t1"].Title = "⠋ Fix login race"
	if got := st.TabDisplayName(tab); got != "Fix login race" {
		t.Fatalf("expected 'Fix login race', got %q", got)
	}

	// Explicit rename overrides live title.
	st.RenameTab(0, 0, "Auth Sprint")
	if got := st.TabDisplayName(tab); got != "Auth Sprint" {
		t.Fatalf("expected explicit rename 'Auth Sprint', got %q", got)
	}

	// Empty rename resets back to dynamic inheritance.
	st.RenameTab(0, 0, "")
	if got := st.TabDisplayName(tab); got != "Fix login race" {
		t.Fatalf("expected reset to dynamic title 'Fix login race', got %q", got)
	}
}
