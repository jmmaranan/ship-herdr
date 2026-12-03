package state

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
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

func TestSharedSeenAndPinnedLabels(t *testing.T) {
	st := NewAppState()
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Cwd:     "/srv/app",
		Status:  &hc.Status{State: "idle", App: "claude"},
		Turn:    3,
		Labels:  map[string]string{"herdr.seen": "2"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2",
		State:   "live",
		Cwd:     "/srv/app",
		Status:  &hc.Status{State: "done", App: "codex"},
		Turn:    4,
		Labels:  map[string]string{"herdr.seen": "4", "herdr.pinned": "1"},
	}
	st.Terminals["t3"] = &hc.Terminal{
		Address: "t3",
		State:   "live",
		Cwd:     "/srv/app",
		Status:  &hc.Status{State: "blocked", App: "gemini"},
		Turn:    1,
		Labels:  map[string]string{"herdr.seen": "1"},
	}

	st.AddWorkspace("app", "/srv/app", "", "t1")
	st.AddTab(0, "Codex", "t2")
	st.AddTab(0, "Gemini", "t3")

	// t1 has turn=3 > herdr.seen=2 -> shows as done (unseen).
	word1, _, _, _, unseen1 := EffectiveTerminalStatus(st.Terminals["t1"], nil)
	if word1 != "done" || !unseen1 {
		t.Fatalf("expected t1 done+unseen when turn>seen, got word=%q unseen=%v", word1, unseen1)
	}
	// t2 has turn=4 == herdr.seen=4 -> transitions from done to idle (seen).
	word2, _, _, _, unseen2 := EffectiveTerminalStatus(st.Terminals["t2"], nil)
	if word2 != "idle" || unseen2 {
		t.Fatalf("expected t2 idle+seen when turn==seen, got word=%q unseen=%v", word2, unseen2)
	}
	// t3 is blocked -> blocked stays blocked regardless of herdr.seen.
	word3, _, _, _, _ := EffectiveTerminalStatus(st.Terminals["t3"], nil)
	if word3 != "blocked" {
		t.Fatalf("expected t3 blocked, got %q", word3)
	}

	// Pinned t2 sorts ahead of blocked t3, followed by unseen-done t1.
	entries := st.AgentEntries()
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}
	if entries[0].TerminalAddr != "t2" || !entries[0].Pinned {
		t.Fatalf("expected pinned t2 first, got %+v", entries[0])
	}
	if entries[1].TerminalAddr != "t3" || entries[1].Status != "blocked" {
		t.Fatalf("expected blocked t3 second, got %+v", entries[1])
	}
	if entries[2].TerminalAddr != "t1" || entries[2].Status != "done" || !entries[2].Unseen {
		t.Fatalf("expected unseen done t1 third, got %+v", entries[2])
	}

	// Clearing status (`state=clear` -> Status == nil) clears displayed status even if Turn > 0.
	st.Terminals["t1"].Status = nil
	if w, _, _, _, u := EffectiveTerminalStatus(st.Terminals["t1"], nil); w != "" || u {
		t.Fatalf("expected empty status after clear, got word=%q unseen=%v", w, u)
	}

	// Verify herdr-core's `msg` wire key decodes into hc.Status.Message.
	var decoded hc.Status
	if err := json.Unmarshal([]byte(`{"state":"blocked","kind":"permission","msg":"Approve plan?"}`), &decoded); err != nil {
		t.Fatalf("unmarshal Status: %v", err)
	}
	if decoded.Message != "Approve plan?" {
		t.Fatalf("expected decoded msg 'Approve plan?', got %q", decoded.Message)
	}
}

func TestSubAgentTreeHierarchyAndMountSplit(t *testing.T) {
	st := NewAppState()
	p1 := "t1"
	p2 := "t2"
	c1 := "t3"
	st.Terminals[p1] = &hc.Terminal{
		Address: p1,
		State:   "live",
		Cwd:     "/srv/app",
		Status:  &hc.Status{State: "working", App: "claude"},
	}
	st.Terminals[p2] = &hc.Terminal{
		Address: p2,
		State:   "live",
		Cwd:     "/srv/app",
		Status:  &hc.Status{State: "idle", App: "codex"},
	}
	// Unmounted child of p2 is blocked -> should bubble urgency so p2 sorts above working p1!
	st.Terminals[c1] = &hc.Terminal{
		Address:   c1,
		State:     "live",
		Cwd:       "/srv/app",
		Parent:    &p2,
		CreatedMs: 10,
		Status:    &hc.Status{State: "error", App: "claude"},
	}
	// Grandchild of p2 (child of c1), status=done -> normalized to idle.
	st.Terminals["t4"] = &hc.Terminal{
		Address:   "t4",
		State:     "live",
		Cwd:       "/srv/app",
		Parent:    &c1,
		CreatedMs: 20,
		Status:    &hc.Status{State: "done", App: "pi"},
	}

	st.AddWorkspace("app", "/srv/app", "", p1)
	st.AddTab(0, "", p2)

	entries := st.AgentEntries()
	if len(entries) != 4 {
		t.Fatalf("expected 4 rows (p2, c1, t4, p1), got %d: %+v", len(entries), entries)
	}
	if entries[0].TerminalAddr != p2 {
		t.Fatalf("expected p2 bubbled first due to blocked sub-agent, got %s", entries[0].TerminalAddr)
	}
	if entries[1].TerminalAddr != c1 || !entries[1].IsSubAgent || entries[1].Mounted || entries[1].TreePrefix != "└ " || entries[1].Status != "blocked" {
		t.Fatalf("unexpected child row: %+v", entries[1])
	}
	if entries[2].TerminalAddr != "t4" || entries[2].Depth != 2 || entries[2].TreePrefix != "  └ " || entries[2].Status != "idle" {
		t.Fatalf("unexpected grandchild row: %+v", entries[2])
	}
	if entries[3].TerminalAddr != p1 {
		t.Fatalf("expected p1 last, got %s", entries[3].TerminalAddr)
	}

	// Focusing unmounted sub-agent c1 mounts it as a vertical split next to parent p2.
	if !st.FocusAgent(1) {
		t.Fatalf("expected FocusAgent(1) to mount unmounted sub-agent c1")
	}
	_, tab, focused := st.FocusedPane()
	if focused == nil || focused.TerminalAddr != c1 {
		t.Fatalf("expected focused pane to be newly mounted %s, got %+v", c1, focused)
	}
	if tab.Layout.PaneCount() != 2 {
		t.Fatalf("expected parent tab to have 2 split panes, got %d", tab.Layout.PaneCount())
	}
	// Now c1 is mounted & nested under p2 -> should still not duplicate as a top-level row!
	entries2 := st.AgentEntries()
	if len(entries2) != 4 {
		t.Fatalf("expected deduplicated 4 rows after mounting sub-agent, got %d", len(entries2))
	}
}

func TestLiveAdoptionNonDisruptiveAndReconcileAfterReconnect(t *testing.T) {
	st := NewAppState()
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/a"}
	ws, tab, pane1 := st.AddWorkspace("alpha", "/srv/a", "", "t1")
	ws.SourceSpaceID = "sp-alpha"
	tab.SourceTabID = "tb-alpha"

	// Terminal without herdr.space is NOT adopted.
	plain := &hc.Terminal{Address: "t-plain", State: "live", Cwd: "/srv/a"}
	if adopted, _, _, _ := st.AdoptLiveTerminal(plain, nil); adopted {
		t.Fatalf("plain terminal without herdr.space should not be auto-adopted")
	}

	// Terminal with matching herdr.tab splits into tab without stealing focus.
	tSplit := &hc.Terminal{
		Address: "t2",
		State:   "live",
		Cwd:     "/srv/a",
		Labels:  map[string]string{"herdr.space": "sp-alpha", "herdr.tab": "tb-alpha"},
	}
	st.Terminals["t2"] = tSplit
	if adopted, wi, ti, _ := st.AdoptLiveTerminal(tSplit, nil); !adopted || wi != 0 || ti != 0 {
		t.Fatalf("expected t2 adopted into ws 0 tab 0, got adopted=%v wi=%d ti=%d", adopted, wi, ti)
	}
	if tab.Layout.PaneCount() != 2 || tab.Layout.Focus != pane1.ID {
		t.Fatalf("expected 2 panes with focus preserved on pane1, count=%d focus=%d", tab.Layout.PaneCount(), tab.Layout.Focus)
	}

	// Terminal with matching herdr.space & new herdr.tab appends tab without changing ActiveTab.
	tTab := &hc.Terminal{
		Address: "t3",
		State:   "live",
		Cwd:     "/srv/a",
		Labels:  map[string]string{"herdr.space": "sp-alpha", "herdr.tab": "tb-2", "where": "alpha / Tests"},
	}
	st.Terminals["t3"] = tTab
	if adopted, wi, ti, _ := st.AdoptLiveTerminal(tTab, nil); !adopted || wi != 0 || ti != 1 {
		t.Fatalf("expected t3 adopted as tab 1 in ws 0, got adopted=%v wi=%d ti=%d", adopted, wi, ti)
	}
	if ws.ActiveTab != 0 || st.TabDisplayName(ws.Tabs[1]) != "Tests" {
		t.Fatalf("expected ActiveTab=0 and inherited tab name 'Tests', got active=%d name=%q", ws.ActiveTab, st.TabDisplayName(ws.Tabs[1]))
	}

	// ReconcileAfterReconnect keeps live/lost terminals, prunes gone t2, and adopts new labeled t4.
	reasonLost := "stopped_by_restart"
	st.ReconcileAfterReconnect([]hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/srv/a", Reason: &reasonLost}, // lost/kept stays mounted!
		{Address: "t3", State: "live", Cwd: "/srv/a"},
		{Address: "t4", State: "live", Cwd: "/srv/beta", Labels: map[string]string{"herdr.space": "sp-beta", "where": "Beta / Deploy"}},
	}, nil)

	if _, _, ok := st.FindPaneByTerminal("t1"); !ok {
		t.Fatalf("expected kept/lost terminal t1 to stay mounted after reconnect")
	}
	if _, _, ok := st.FindPaneByTerminal("t2"); ok {
		t.Fatalf("expected gone terminal t2 to be pruned after reconnect")
	}
	if len(st.Workspaces) != 2 || st.Workspaces[1].Name != "Beta" {
		t.Fatalf("expected newly adopted Beta workspace, got %d workspaces", len(st.Workspaces))
	}
	if st.ActiveWorkspace != 0 {
		t.Fatalf("expected ActiveWorkspace preserved at 0, got %d", st.ActiveWorkspace)
	}
}

func TestSidebarGroupingSortingAndAttentionFilter(t *testing.T) {
	st := NewAppState()
	claudeParent := "t1"
	claudeChild := "t6"
	nameAlpha := "alpha-claude"
	nameZulu := "zulu-gemini"
	nameBeta := "beta-codex"
	nameShell := "shell-zsh"
	nameVim := "editor-nvim"
	statusOld := uint64(1000)
	statusMid := uint64(2000)
	statusNew := uint64(3000)

	st.Terminals[claudeParent] = &hc.Terminal{
		Address: claudeParent, State: "live", Cwd: "/srv/app", Name: &nameAlpha,
		CreatedMs: 100, StatusMs: &statusOld,
		Status: &hc.Status{State: "working", App: "claude"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2", State: "live", Cwd: "/srv/app", Name: &nameZulu,
		CreatedMs: 200, StatusMs: &statusNew,
		Status: &hc.Status{State: "idle", App: "gemini"},
	}
	st.Terminals["t3"] = &hc.Terminal{
		Address: "t3", State: "live", Cwd: "/srv/app", Name: &nameBeta,
		CreatedMs: 150, StatusMs: &statusMid,
		Status: &hc.Status{State: "blocked", App: "codex"},
		Labels: map[string]string{"herdr.pinned": "1"},
	}
	st.Terminals["t4"] = &hc.Terminal{
		Address: "t4", State: "live", Cwd: "/srv/app", Name: &nameShell,
		CreatedMs: 500, Argv: []string{"/bin/zsh"},
	}
	st.Terminals["t5"] = &hc.Terminal{
		Address: "t5", State: "live", Cwd: "/srv/app", Name: &nameVim,
		CreatedMs: 900, Foreground: &hc.Foreground{Name: "nvim", Argv: []string{"nvim", "main.go"}},
	}
	// Sub-agent under t1 with live activity timestamp > all others -> should bubble up to t1!
	st.Terminals[claudeChild] = &hc.Terminal{
		Address: claudeChild, State: "live", Cwd: "/srv/app", Parent: &claudeParent,
		CreatedMs: 250, Status: &hc.Status{State: "working", App: "claude"},
	}
	st.TouchTerminalActivity(claudeChild, 9999)

	st.AddWorkspace("app", "/srv/app", "", claudeParent)
	st.AddTab(0, "", "t2")
	st.AddTab(0, "", "t3")
	st.AddTab(0, "", "t4")
	st.AddTab(0, "", "t5")

	// 1. Default grouping = "type" -> PINNED (1) + AGENTS (2) + TERMINALS (2) headers, pinned Codex in PINNED.
	rows, entries := st.SidebarLowerRows()
	if len(entries) != 6 { // t3(pinned), t1, t6(sub), t2, t5, t4
		t.Fatalf("expected 6 entries in type mode, got %d", len(entries))
	}
	var headers []string
	for _, r := range rows {
		if r.Kind == SidebarRowGroupHeader {
			headers = append(headers, r.GroupKey+":"+r.GroupTitle)
		}
	}
	if len(headers) != 3 || headers[0] != "pinned:PINNED" || headers[1] != "agents:AGENTS" || headers[2] != "terminals:TERMINALS" {
		t.Fatalf("unexpected type group headers: %v", headers)
	}
	if entries[0].TerminalAddr != "t3" || entries[1].TerminalAddr != "t1" || entries[2].TerminalAddr != claudeChild || entries[3].TerminalAddr != "t2" {
		t.Fatalf("unexpected attention order in pinned+agents groups: %v %v %v %v",
			entries[0].TerminalAddr, entries[1].TerminalAddr, entries[2].TerminalAddr, entries[3].TerminalAddr)
	}

	// Collapsing "pinned" hides pinned t3 while keeping agents and terminals.
	st.ToggleSidebarGroupCollapse("pinned")
	rowsPinCol, entriesPinCol := st.SidebarLowerRows()
	if len(entriesPinCol) != 5 {
		t.Fatalf("expected 5 entries when pinned collapsed, got %d", len(entriesPinCol))
	}
	if !rowsPinCol[0].Collapsed || rowsPinCol[0].GroupKey != "pinned" {
		t.Fatalf("expected first row to be collapsed pinned header, got %+v", rowsPinCol[0])
	}
	st.ToggleSidebarGroupCollapse("pinned") // expand again

	// Collapsing "agents" hides non-pinned agent entries while preserving pinned t3 and terminals.
	st.ToggleSidebarGroupCollapse("agents")
	rowsCol, entriesCol := st.SidebarLowerRows()
	if len(entriesCol) != 3 || entriesCol[0].TerminalAddr != "t3" || entriesCol[1].IsAgent || entriesCol[2].IsAgent {
		t.Fatalf("expected pinned t3 + 2 terminal entries when agents collapsed, got %+v", entriesCol)
	}
	foundCollapsedAgents := false
	for _, r := range rowsCol {
		if r.Kind == SidebarRowGroupHeader && r.GroupKey == "agents" && r.Collapsed {
			foundCollapsedAgents = true
		}
	}
	if !foundCollapsedAgents {
		t.Fatalf("expected collapsed agents header, got %+v", rowsCol)
	}
	st.ToggleSidebarGroupCollapse("agents") // expand again

	// 2. Grouping = "agent" -> PINNED at top, then Claude Code & Gemini (with program icon) + Terminals.
	st.SidebarGroupBy = "agent"
	rowsAg, _ := st.SidebarLowerRows()
	headers = nil
	for _, r := range rowsAg {
		if r.Kind == SidebarRowGroupHeader {
			if r.GroupKey != "pinned" && r.GroupKey != "terminals" && !r.HasProgram {
				t.Errorf("agent group header %q missing program metadata", r.GroupKey)
			}
			headers = append(headers, r.GroupKey)
		}
	}
	if len(headers) != 4 || headers[0] != "pinned" || headers[len(headers)-1] != "terminals" {
		t.Fatalf("expected pinned + 2 agent groups + terminals at bottom, got %v", headers)
	}

	// 3. Grouping = "none" + Sort by "updated" desc -> pinned t3 first, then t1 (bubbled 9999 from child t6!), then t2 (3000), then t5 (900), then t4 (500).
	st.SidebarGroupBy = "none"
	st.SidebarSortBy = "updated"
	st.SidebarSortDir = "desc"
	rowsNone, entriesUpd := st.SidebarLowerRows()
	for _, r := range rowsNone {
		if r.Kind == SidebarRowGroupHeader {
			t.Fatalf("group_by=none must not emit group headers, got %+v", r)
		}
	}
	if entriesUpd[0].TerminalAddr != "t3" || entriesUpd[1].TerminalAddr != "t1" || entriesUpd[2].TerminalAddr != claudeChild || entriesUpd[3].TerminalAddr != "t2" || entriesUpd[4].TerminalAddr != "t5" || entriesUpd[5].TerminalAddr != "t4" {
		t.Fatalf("unexpected updated desc order: %v", []string{
			entriesUpd[0].TerminalAddr, entriesUpd[1].TerminalAddr, entriesUpd[2].TerminalAddr,
			entriesUpd[3].TerminalAddr, entriesUpd[4].TerminalAddr, entriesUpd[5].TerminalAddr,
		})
	}

	// Sort by "updated" asc -> pinned t3 still first, then oldest non-pinned t4 (500) before t5 (900), t2 (3000), t1 (9999).
	st.SidebarSortDir = "asc"
	_, entriesUpdAsc := st.SidebarLowerRows()
	if entriesUpdAsc[0].TerminalAddr != "t3" || entriesUpdAsc[1].TerminalAddr != "t4" || entriesUpdAsc[2].TerminalAddr != "t5" {
		t.Fatalf("unexpected updated asc order: %v %v %v",
			entriesUpdAsc[0].TerminalAddr, entriesUpdAsc[1].TerminalAddr, entriesUpdAsc[2].TerminalAddr)
	}

	// 4. Sort by "name" asc (A->Z) vs desc (Z->A) among non-pinned items.
	// Mounted display names: Codex (pinned t3), Claude Code (t1+t6), Gemini (t2), Neovim (t5), zsh (t4).
	st.SidebarSortBy = "name"
	st.SidebarSortDir = "asc"
	_, entriesAZ := st.SidebarLowerRows()
	if entriesAZ[0].TerminalAddr != "t3" || entriesAZ[1].TerminalAddr != "t1" || entriesAZ[3].TerminalAddr != "t2" || entriesAZ[4].TerminalAddr != "t5" || entriesAZ[5].TerminalAddr != "t4" {
		t.Fatalf("unexpected name asc order: %v %v %v %v %v",
			entriesAZ[0].PaneName, entriesAZ[1].PaneName, entriesAZ[3].PaneName, entriesAZ[4].PaneName, entriesAZ[5].PaneName)
	}

	st.SidebarSortDir = "desc"
	_, entriesZA := st.SidebarLowerRows()
	// Pinned t3 first, then zsh (t4), Neovim (t5), Gemini (t2), Claude Code (t1 + t6).
	if entriesZA[0].TerminalAddr != "t3" || entriesZA[1].TerminalAddr != "t4" || entriesZA[2].TerminalAddr != "t5" || entriesZA[3].TerminalAddr != "t2" || entriesZA[4].TerminalAddr != "t1" {
		t.Fatalf("unexpected name desc order: %v %v %v %v %v",
			entriesZA[0].PaneName, entriesZA[1].PaneName, entriesZA[2].PaneName, entriesZA[3].PaneName, entriesZA[4].PaneName)
	}

	// 5. Attention-only filter hides idle t2 and plain terminals t4/t5, keeping pinned t3 and working t1+t6.
	st.SidebarAttentionOnly = true
	_, entriesAtt := st.SidebarLowerRows()
	if len(entriesAtt) != 3 {
		t.Fatalf("expected 3 entries under attention_only (t3, t1, t6), got %d: %+v", len(entriesAtt), entriesAtt)
	}

	// 6. CycleSidebarSort visits both directions of each sort type before advancing.
	st.SidebarSortBy = "attention"
	st.SidebarSortDir = "desc"
	wantCycle := [][2]string{
		{"attention", "asc"},
		{"updated", "desc"},
		{"updated", "asc"},
		{"name", "asc"},
		{"name", "desc"},
		{"attention", "desc"},
	}
	for i, want := range wantCycle {
		gotBy, gotDir := st.CycleSidebarSort()
		if gotBy != want[0] || gotDir != want[1] {
			t.Fatalf("CycleSidebarSort step %d: got (%q, %q), want (%q, %q)", i+1, gotBy, gotDir, want[0], want[1])
		}
	}
}

func TestNotificationHistoryDedupeReadFilterAndDismiss(t *testing.T) {
	st := NewAppState()
	n1, n2 := "claude", "codex"
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", Name: &n1, Argv: []string{"claude"}, State: "running"}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", Name: &n2, Argv: []string{"codex"}, State: "running"}
	_, _, p1 := st.AddWorkspace("api", "/tmp/api", "", "t1")
	_, _, p2 := st.AddWorkspace("web", "/tmp/web", "", "t2")
	st.SwitchWorkspace(0)

	loc1 := PaneLocation{WorkspaceIdx: 0, TabIdx: 0, PaneID: p1.ID, TerminalAddr: "t1"}
	loc2 := PaneLocation{WorkspaceIdx: 1, TabIdx: 0, PaneID: p2.ID, TerminalAddr: "t2"}

	st.PushRichNotification(Notification{Target: loc2, Status: "blocked", Message: "Allow bash?", Summary: "codex: blocked — Allow bash?"})
	// Subsequent alerts for the same terminal collapse into a single row (never duplicate rows per agent).
	st.PushRichNotification(Notification{Target: loc2, Status: "done", Message: "First turn done", Summary: "codex: done"})
	st.PushRichNotification(Notification{Target: loc2, Status: "blocked", Message: "Allow bash?", Summary: "codex: blocked — Allow bash?"})
	if len(st.Notifications) != 1 {
		t.Fatalf("expected same-terminal alerts to collapse to 1 row, got %d", len(st.Notifications))
	}
	st.PushRichNotification(Notification{Target: loc1, Status: "done", Summary: "claude: done"})
	// Another alert for loc2 replaces the older loc2 row and lifts it back to top without duplicating.
	st.PushRichNotification(Notification{Target: loc2, Status: "blocked", Message: "Allow bash?", Summary: "codex: blocked — Allow bash?"})
	if len(st.Notifications) != 2 || st.Notifications[0].Target.TerminalAddr != "t2" || st.Notifications[1].Target.TerminalAddr != "t1" {
		t.Fatalf("expected deduplicated [t2, t1], got %+v", st.Notifications)
	}
	if got := st.UnreadNotificationCount(); got != 2 {
		t.Fatalf("UnreadNotificationCount = %d, want 2", got)
	}

	// Filters: all=2, unread=2, blocked=1, query="bash"=1.
	if got := len(st.FilteredNotifications("", "")); got != 2 {
		t.Fatalf("all filter = %d, want 2", got)
	}
	if got := len(st.FilteredNotifications("blocked", "")); got != 1 || st.FilteredNotifications("blocked", "")[0].Target.TerminalAddr != "t2" {
		t.Fatalf("blocked filter mismatch: %+v", st.FilteredNotifications("blocked", ""))
	}
	if got := len(st.FilteredNotifications("", "bash")); got != 1 {
		t.Fatalf("query filter = %d, want 1", got)
	}

	// OpenLatestNotification focuses newest unread (t2) and marks it read WITHOUT erasing history.
	if !st.OpenLatestNotification() {
		t.Fatalf("expected OpenLatestNotification to succeed")
	}
	if len(st.Notifications) != 2 || st.UnreadNotificationCount() != 1 {
		t.Fatalf("expected 2 history items with 1 unread after OpenLatestNotification, got len=%d unread=%d",
			len(st.Notifications), st.UnreadNotificationCount())
	}
	if got := len(st.FilteredNotifications("unread", "")); got != 1 || st.FilteredNotifications("unread", "")[0].Target.TerminalAddr != "t1" {
		t.Fatalf("expected t1 to remain unread, got %+v", st.FilteredNotifications("unread", ""))
	}

	// Dismiss single entry and verify cap at 50 across distinct terminals + ClearNotifications.
	dismissID := st.Notifications[0].ID
	if !st.DismissNotification(dismissID) || len(st.Notifications) != 1 {
		t.Fatalf("DismissNotification failed, len=%d", len(st.Notifications))
	}
	for i := 0; i < 60; i++ {
		locN := PaneLocation{WorkspaceIdx: 0, TabIdx: 0, PaneID: p1.ID, TerminalAddr: fmt.Sprintf("tx%d", i)}
		st.PushNotification(locN, "done", fmt.Sprintf("done #%d", i))
	}
	if len(st.Notifications) != 50 {
		t.Fatalf("expected history cap 50, got %d", len(st.Notifications))
	}
	st.ClearNotifications()
	if len(st.Notifications) != 0 {
		t.Fatalf("expected ClearNotifications to empty history, got %d", len(st.Notifications))
	}
}

func TestExitedAgentTabFallsBackToFolderNameAndShellIcon(t *testing.T) {
	st := NewAppState()
	tmpl := "claude"
	st.Terminals["t1"] = &hc.Terminal{
		Address:    "t1",
		State:      "live",
		Cwd:        "/home/dev/ship-herdr",
		Reported:   true,
		Template:   &tmpl,
		Argv:       []string{"zsh", "-ic", `"$@"; exec "$0" -i`, "zsh", "claude"},
		Status:     &hc.Status{State: "idle"},
		Foreground: &hc.Foreground{Name: "-zsh", Argv: []string{"-zsh"}, Cwd: "/home/dev/ship-herdr"},
	}
	_, tab, _ := st.AddWorkspace("gemini", "/home/dev", "", "t1")

	_, _, prog := st.TabLeadPane(tab)
	if !prog.IsShell || prog.IsAgent || prog.UnicodeIcon != '❯' {
		t.Fatalf("expected exited agent to revert to shell icon '❯', got %+v", prog)
	}
	if got := st.TabDisplayName(tab); got != "ship-herdr" {
		t.Fatalf("TabDisplayName after agent exit = %q, want %q", got, "ship-herdr")
	}

	// Entry must move into TERMINALS (not AGENTS) in HERD.
	rows, entries := st.SidebarLowerRows()
	if len(entries) != 1 || entries[0].IsAgent {
		t.Fatalf("expected exited agent to move to TERMINALS, got %+v", entries)
	}
	if len(rows) < 2 || rows[0].GroupKey != "terminals" {
		t.Fatalf("expected TERMINALS header for exited agent, got %+v", rows)
	}

	// When cwd is empty, fall back to shell name ("zsh").
	st.Terminals["t1"].Cwd = ""
	st.Terminals["t1"].Foreground.Cwd = ""
	tab.Panes[tab.Layout.Focus].LastKnownCwd = ""
	if got := st.TabDisplayName(tab); got != "zsh" {
		t.Fatalf("TabDisplayName with empty cwd = %q, want %q", got, "zsh")
	}
}

func TestHerdAttentionSortStabilityAndAnchoredSelection(t *testing.T) {
	st := NewAppState()
	n1, n2 := "claude", "codex"
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", Name: &n1, Argv: []string{"claude"}, State: "live", Status: &hc.Status{State: "working"}}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", Name: &n2, Argv: []string{"codex"}, State: "live", Status: &hc.Status{State: "working"}}
	st.AddWorkspace("ws1", "/tmp/ws1", "", "t1")
	st.AddTab(0, "", "t2")

	// 1. Default attention sort: rapid alternating PTY activity on two parallel working agents must NEVER swap their order!
	st.TouchTerminalActivity("t1", 1000)
	st.TouchTerminalActivity("t2", 2000)
	_, entries1 := st.SidebarLowerRows()
	if len(entries1) != 2 || entries1[0].TerminalAddr != "t1" || entries1[1].TerminalAddr != "t2" {
		t.Fatalf("expected stable structural order [t1, t2], got %+v", entries1)
	}
	st.TouchTerminalActivity("t1", 3000)
	_, entries2 := st.SidebarLowerRows()
	if entries2[0].TerminalAddr != "t1" || entries2[1].TerminalAddr != "t2" {
		t.Fatalf("parallel working agents jittered after TouchTerminalActivity: got [%s, %s]", entries2[0].TerminalAddr, entries2[1].TerminalAddr)
	}
	st.TouchTerminalActivity("t2", 4000)
	_, entries3 := st.SidebarLowerRows()
	if entries3[0].TerminalAddr != "t1" || entries3[1].TerminalAddr != "t2" {
		t.Fatalf("parallel working agents jittered on second TouchTerminalActivity: got [%s, %s]", entries3[0].TerminalAddr, entries3[1].TerminalAddr)
	}

	// 2. Identity-anchored selection: even when rows DO reorder (e.g. updated sort), SyncSelectedAgentRow follows the selected agent!
	st.SidebarSortBy = "updated"
	st.SidebarSortDir = "desc"
	rowsUpd1, _ := st.SidebarLowerRows() // header + t2 (4000) + t1 (3000)
	st.SelectAgentRow(rowsUpd1, 2)       // select t1
	if rowsUpd1[st.SelectedAgentRow].Entry.TerminalAddr != "t1" || st.SelectedAgentKey != "entry:t1" {
		t.Fatalf("expected SelectedAgentKey=entry:t1, got idx=%d key=%q", st.SelectedAgentRow, st.SelectedAgentKey)
	}
	// Now t1 gets newer activity and swaps above t2 -> SyncSelectedAgentRow must keep pointing at t1 (row 1)!
	st.TouchTerminalActivity("t1", 9000)
	rowsUpd2, _ := st.SidebarLowerRows()
	st.SyncSelectedAgentRow(rowsUpd2)
	if got := rowsUpd2[st.SelectedAgentRow].Entry.TerminalAddr; got != "t1" {
		t.Fatalf("expected anchored selection to follow t1 after reorder, got %q (idx=%d)", got, st.SelectedAgentRow)
	}
}

func TestRenameTabAndWorkspaceSurviveHerdrAppSyncAndRestore(t *testing.T) {
	live := []hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/srv/gemini", Status: &hc.Status{State: "idle", App: "claude"}, Title: "Claude Code"},
		{Address: "t2", State: "live", Cwd: "/srv/gemini", Argv: []string{"/bin/bash"}},
	}
	herdrAppDoc := json.RawMessage(`{
		"spaces": [
			{
				"id": "sp1",
				"name": "gemini",
				"folder": "/srv/gemini",
				"tabs": [
					{"id": "tb1", "name": "herdr-go", "root": {"id": "b1", "type": "block", "content": {"terminal": "t1"}}}
				]
			}
		]
	}`)

	// 1. Initial restore inherits space "gemini" and tab "herdr-go" from herdr-app.
	st := NewAppState()
	st.RestoreAndReconcileWithHerdrApp(nil, map[string]json.RawMessage{"": herdrAppDoc}, live)
	if st.Workspaces[0].Name != "gemini" || st.TabDisplayName(st.Workspaces[0].Tabs[0]) != "herdr-go" {
		t.Fatalf("unexpected initial import: ws=%q tab=%q", st.Workspaces[0].Name, st.TabDisplayName(st.Workspaces[0].Tabs[0]))
	}

	// 2. Rename tab to "ship-herdr" and workspace to "ship-ws" inside ship-herdr.
	if !st.RenameTab(0, 0, "ship-herdr") {
		t.Fatalf("RenameTab failed")
	}
	if !st.RenameWorkspace(0, "ship-ws") {
		t.Fatalf("RenameWorkspace failed")
	}

	// 3. Stale herdr-app doc sync (tb1 still named "herdr-go", sp1 still "gemini") MUST NOT clobber!
	if st.SyncHerdrAppNames("", herdrAppDoc) {
		t.Fatalf("expected SyncHerdrAppNames with identical herdr-app doc to report no changes")
	}
	// Even when another tab in herdr-app updates, tb1 ("ship-herdr") and sp1 ("ship-ws") MUST stay intact!
	unrelatedUpdate := json.RawMessage(`{
		"spaces": [
			{
				"id": "sp1",
				"name": "gemini",
				"folder": "/srv/gemini",
				"tabs": [
					{"id": "tb1", "name": "herdr-go", "root": {"id": "b1", "type": "block", "content": {"terminal": "t1"}}},
					{"id": "tb2", "name": "other", "root": {"id": "b2", "type": "block", "content": {"terminal": "t2"}}}
				]
			}
		]
	}`)
	_ = st.SyncHerdrAppNames("", unrelatedUpdate)
	if st.Workspaces[0].Name != "ship-ws" || st.TabDisplayName(st.Workspaces[0].Tabs[0]) != "ship-herdr" {
		t.Fatalf("local rename was clobbered: ws=%q tab=%q", st.Workspaces[0].Name, st.TabDisplayName(st.Workspaces[0].Tabs[0]))
	}

	// 4. Persist & restore ship-herdr doc alongside the same stale herdr-app doc -> local renames stick!
	shipRaw, err := json.Marshal(st.ExportDoc())
	if err != nil {
		t.Fatalf("marshal ExportDoc: %v", err)
	}
	restored := NewAppState()
	restored.RestoreAndReconcileWithHerdrApp(shipRaw, map[string]json.RawMessage{"": unrelatedUpdate}, live)
	if restored.Workspaces[0].Name != "ship-ws" || restored.TabDisplayName(restored.Workspaces[0].Tabs[0]) != "ship-herdr" {
		t.Fatalf("restored names reverted: ws=%q tab=%q", restored.Workspaces[0].Name, restored.TabDisplayName(restored.Workspaces[0].Tabs[0]))
	}
	if restored.SyncHerdrAppNames("", unrelatedUpdate) {
		t.Fatalf("post-restore stale herdr-app sync should not clobber local renames")
	}
	if restored.TabDisplayName(restored.Workspaces[0].Tabs[0]) != "ship-herdr" {
		t.Fatalf("tab name clobbered after restore + sync: got %q", restored.TabDisplayName(restored.Workspaces[0].Tabs[0]))
	}

	// 5. Legacy ship-herdr doc (without local_name_override/herdr_app_name) that saved "ship-herdr"
	//    while herdr-app still says "herdr-go" auto-upgrades and stays "ship-herdr"!
	legacyShip := json.RawMessage(`{
		"schema_version": 1,
		"active_workspace": 0,
		"sidebar_visible": true,
		"sidebar_width": 28,
		"sidebar_split_ratio": 0.45,
		"workspaces": [{
			"id": "ws-1", "name": "ship-ws", "cwd": "/srv/gemini", "source_space_id": "sp1", "active_tab": 0,
			"tabs": [{
				"id": "tab-1", "name": "ship-herdr", "custom_name": true, "source_tab_id": "tb1",
				"layout": {"root": {"pane": 1}, "focus": 1},
				"panes": [{"id": 1, "terminal_addr": "t1", "last_known_cwd": "/srv/gemini"}]
			}]
		}]
	}`)
	upgraded := NewAppState()
	upgraded.RestoreAndReconcileWithHerdrApp(legacyShip, map[string]json.RawMessage{"": herdrAppDoc}, live)
	if upgraded.SyncHerdrAppNames("", herdrAppDoc) {
		t.Fatalf("legacy saved rename should not be clobbered by stale herdr-app doc")
	}
	if upgraded.Workspaces[0].Name != "ship-ws" || upgraded.TabDisplayName(upgraded.Workspaces[0].Tabs[0]) != "ship-herdr" {
		t.Fatalf("legacy upgraded rename reverted: ws=%q tab=%q", upgraded.Workspaces[0].Name, upgraded.TabDisplayName(upgraded.Workspaces[0].Tabs[0]))
	}

	// 6. Clearing a tab name in ship-herdr stays cleared across stale herdr-app syncs & restart.
	restored.RenameTab(0, 0, "")
	if restored.SyncHerdrAppNames("", unrelatedUpdate) {
		t.Fatalf("stale herdr-app sync should not restore cleared tab name")
	}
	if restored.Workspaces[0].Tabs[0].CustomName {
		t.Fatalf("expected cleared tab to remain CustomName=false")
	}

	// 7. A genuine NEW rename made later inside herdr-app ("herdr-go" -> "Renamed In App") still syncs!
	freshAppRename := json.RawMessage(`{
		"spaces": [{
			"id": "sp1", "name": "Renamed Space", "folder": "/srv/gemini",
			"tabs": [{"id": "tb1", "name": "Renamed In App", "root": {"id": "b1", "type": "block", "content": {"terminal": "t1"}}}]
		}]
	}`)
	if !restored.SyncHerdrAppNames("", freshAppRename) {
		t.Fatalf("expected genuine new herdr-app rename to sync")
	}
	if restored.Workspaces[0].Name != "Renamed Space" || restored.TabDisplayName(restored.Workspaces[0].Tabs[0]) != "Renamed In App" {
		t.Fatalf("expected fresh herdr-app rename to apply, got ws=%q tab=%q",
			restored.Workspaces[0].Name, restored.TabDisplayName(restored.Workspaces[0].Tabs[0]))
	}

	// 8. A ship-created tab (with ship-tb-... SourceTabID) custom-named in ship is NOT clobbered
	//    when herdr-app later mounts the same terminal under another tab name.
	shipCreated := NewAppState()
	shipCreated.Terminals["t2"] = &live[1]
	shipCreated.AddWorkspace("local", "/srv/gemini", "", "t2")
	shipCreated.RenameTab(0, 0, "my-ship-tab")
	if shipCreated.SyncHerdrAppNames("", unrelatedUpdate) {
		t.Fatalf("ship-created custom tab name should not be clobbered when linked to herdr-app")
	}
	if shipCreated.TabDisplayName(shipCreated.Workspaces[0].Tabs[0]) != "my-ship-tab" {
		t.Fatalf("expected my-ship-tab, got %q", shipCreated.TabDisplayName(shipCreated.Workspaces[0].Tabs[0]))
	}
}

func TestAlertsAndHerdStatesStayInSync(t *testing.T) {
	st := NewAppState()
	n1, n2 := "claude", "codex"
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", Name: &n1, State: "live", Turn: 1,
		Labels: map[string]string{"herdr.seen": "1"},
		Status: &hc.Status{State: "idle", App: "claude"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2", Name: &n2, State: "live", Turn: 2,
		Labels: map[string]string{"herdr.seen": "1"},
		Status: &hc.Status{State: "blocked", Kind: "permission", Message: "Allow rm?", App: "codex"},
	}
	_, _, p1 := st.AddWorkspace("api", "/tmp/api", "", "t1")
	_, _, p2 := st.AddWorkspace("web", "/tmp/web", "", "t2")
	st.SwitchWorkspace(0) // focus t1; t2 is background blocked + unseen

	// 1. Bootstrap sync seeds blocked background terminal t2 into Alerts matching HERD.
	st.SyncNotificationsFromLiveTerminals(p1.TerminalAddr)
	if got := st.UnreadNotificationCount(); got != 1 {
		t.Fatalf("expected 1 seeded unread alert for blocked t2, got %d", got)
	}
	if got := len(st.FilteredNotifications("blocked", "")); got != 1 {
		t.Fatalf("expected 1 blocked alert, got %d", got)
	}

	// 2. Pushing a second alert for the same terminal supersedes prior unread (stays 1:1 with HERD).
	st.PushRichNotification(Notification{
		Target:  PaneLocation{WorkspaceIdx: 1, TabIdx: 0, PaneID: p2.ID, TerminalAddr: "t2"},
		Status:  "blocked",
		Message: "Allow second tool?",
		Summary: "codex: blocked — Allow second tool?",
	})
	if got := st.UnreadNotificationCount(); got != 1 {
		t.Fatalf("expected 1 unread alert per terminal, got %d", got)
	}

	// 3. When t2 resumes working, Alerts immediately resolve (0 unread, 0 blocked, live status = working).
	st.Terminals["t2"].Status = &hc.Status{State: "working", App: "codex"}
	st.SyncTerminalNotificationState("t2")
	if got := st.UnreadNotificationCount(); got != 0 {
		t.Fatalf("expected 0 unread alerts once t2 resumed working, got %d", got)
	}
	if got := len(st.FilteredNotifications("blocked", "")); got != 0 {
		t.Fatalf("expected 0 blocked alerts once t2 resumed working, got %d", got)
	}
	if liveStatus, _, _ := st.NotificationLiveStatus(st.Notifications[0]); liveStatus != "working" {
		t.Fatalf("expected live status 'working' in Alert Inbox, got %q", liveStatus)
	}

	// 4. Marking t2 unread (herdr.seen < turn) + EnsureUnreadNotification syncs into Alerts,
	//    and switching focus to t2 (SwitchWorkspace(1) -> MarkFocusedSeen) clears BOTH HERD & Alerts!
	st.Terminals["t2"].Status = &hc.Status{State: "done", App: "codex"}
	st.Terminals["t2"].Labels["herdr.seen"] = "1"
	st.Terminals["t2"].Turn = 2
	if !st.EnsureUnreadNotification("t2") || st.UnreadNotificationCount() != 1 {
		t.Fatalf("expected EnsureUnreadNotification to reflect unread t2 in Alerts")
	}
	st.RenameWorkspace(1, "frontend")
	st.RenameTab(1, 0, "ship-ui")
	termName, wsName := st.NotificationLiveNames(st.Notifications[0])
	if wsName != "frontend" || termName != "ship-ui" {
		t.Fatalf("expected live renamed ws/tab in alert, got %q / %q", wsName, termName)
	}
	st.SwitchWorkspace(1) // focuses t2 -> MarkFocusedSeen
	if got := st.UnreadNotificationCount(); got != 0 {
		t.Fatalf("expected switching focus to t2 to clear its unread alerts, got %d", got)
	}

	// 5. Removing a terminal clears any unread alert pointing at it.
	st.SwitchWorkspace(0)
	st.EnsureUnreadNotification("t2")
	if st.UnreadNotificationCount() != 1 {
		t.Fatalf("expected 1 unread alert before removal")
	}
	delete(st.Terminals, "t2")
	st.SyncTerminalNotificationState("t2")
	if st.UnreadNotificationCount() != 0 {
		t.Fatalf("expected 0 unread alerts after terminal removed, got %d", st.UnreadNotificationCount())
	}
	_ = p2
}

func TestAgentRenameViaShipNameLabelMountedAndSubAgent(t *testing.T) {
	st := NewAppState()
	parent := "t1"
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live", Argv: []string{"claude"},
		Status: &hc.Status{State: "idle", App: "claude"},
		Labels: map[string]string{"ship.name": "architect"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2", State: "live", Parent: &parent, Argv: []string{"codex"},
		Status: &hc.Status{State: "working", App: "codex"},
		Labels: map[string]string{"ship.name": "sub-reviewer"},
	}
	st.AddWorkspace("repo", "/tmp/repo", "", "t1")

	if got := st.TabDisplayName(st.Workspaces[0].Tabs[0]); got != "architect" {
		t.Fatalf("expected auto-named tab to inherit ship.name 'architect', got %q", got)
	}
	if addr, ok := st.ResolveTerminalAddress("architect"); !ok || addr != "t1" {
		t.Fatalf("expected ResolveTerminalAddress('architect') -> t1, got (%q, %v)", addr, ok)
	}
	if addr, ok := st.ResolveTerminalAddress("sub-reviewer"); !ok || addr != "t2" {
		t.Fatalf("expected ResolveTerminalAddress('sub-reviewer') -> t2, got (%q, %v)", addr, ok)
	}
	entries := st.AgentEntries()
	foundParent, foundSub := false, false
	for _, e := range entries {
		if e.TerminalAddr == "t1" && e.PaneName == "architect" {
			foundParent = true
		}
		if e.TerminalAddr == "t2" && e.PaneName == "sub-reviewer" && !e.Mounted {
			foundSub = true
		}
	}
	if !foundParent || !foundSub {
		t.Fatalf("expected both mounted and unmounted ship.name labels in AgentEntries: %+v", entries)
	}
}

func TestRestoreSeedsIDCounterDeduplicatesIDsAndStrictResolversRejectAmbiguity(t *testing.T) {
	live := []hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/tmp/a"},
		{Address: "t2", State: "live", Cwd: "/tmp/b"},
		{Address: "t3", State: "live", Cwd: "/tmp/c"},
		{Address: "t4", State: "live", Cwd: "/tmp/d"},
	}
	// Persisted doc with high IDs (ws-17, tab-9) and pre-existing duplicate IDs (ws-17, tab-9).
	doc := json.RawMessage(`{
		"schema_version": 1,
		"active_workspace": 0,
		"workspaces": [
			{
				"id": "ws-17", "name": "alpha", "cwd": "/tmp/a", "active_tab": 0,
				"tabs": [
					{"id": "tab-9", "name": "one", "custom_name": true, "layout": {"root": {"pane": 1}, "focus": 1}, "panes": [{"id": 1, "terminal_addr": "t1"}]},
					{"id": "tab-9", "name": "two", "custom_name": true, "layout": {"root": {"pane": 2}, "focus": 2}, "panes": [{"id": 2, "terminal_addr": "t2"}]}
				]
			},
			{
				"id": "ws-17", "name": "beta", "cwd": "/tmp/c", "active_tab": 0,
				"tabs": [
					{"id": "tab-2", "name": "three", "custom_name": true, "layout": {"root": {"pane": 3}, "focus": 3}, "panes": [{"id": 3, "terminal_addr": "t3"}]}
				]
			}
		]
	}`)

	st := NewAppState()
	st.RestoreAndReconcile(doc, live)
	if len(st.Workspaces) < 2 {
		t.Fatalf("expected at least 2 restored workspaces, got %d", len(st.Workspaces))
	}
	// Duplicate workspace and tab IDs must be self-healed to unique IDs above 17.
	if st.Workspaces[0].ID == st.Workspaces[1].ID {
		t.Fatalf("duplicate workspace ID was not self-healed: both %q", st.Workspaces[0].ID)
	}
	if st.Workspaces[0].Tabs[0].ID == st.Workspaces[0].Tabs[1].ID {
		t.Fatalf("duplicate tab ID was not self-healed: both %q", st.Workspaces[0].Tabs[0].ID)
	}
	if !st.StateDirty {
		t.Fatalf("expected StateDirty=true after self-healing duplicate IDs")
	}
	// Subsequent AddWorkspace / AddTab must generate strictly fresh IDs (never colliding with ws-17 or tab-9).
	seenWS := map[string]bool{}
	seenTab := map[string]bool{}
	for _, ws := range st.Workspaces {
		seenWS[ws.ID] = true
		for _, tb := range ws.Tabs {
			seenTab[tb.ID] = true
		}
	}
	newWS, newTab, _ := st.AddWorkspace("gamma", "/tmp/g", "", "t5")
	if seenWS[newWS.ID] || seenTab[newTab.ID] {
		t.Fatalf("AddWorkspace collided with existing IDs: ws=%q tab=%q", newWS.ID, newTab.ID)
	}

	// Strict resolvers must reject duplicate names with an ambiguous error listing candidates.
	st.Workspaces[0].Name = "dup-space"
	st.Workspaces[1].Name = "dup-space"
	if _, err := st.ResolveWorkspaceIndexStrict("dup-space"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguous workspace error, got %v", err)
	}
	st.Workspaces[0].Tabs[0].Name = "dup-tab"
	st.Workspaces[0].Tabs[1].Name = "dup-tab"
	if _, err := st.ResolveTabIndexStrict(0, "dup-tab"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguous tab error, got %v", err)
	}
	// Resolving by unique ID or 1-based index still works unambiguously.
	if idx, err := st.ResolveWorkspaceIndexStrict(st.Workspaces[1].ID); err != nil || idx != 1 {
		t.Fatalf("ResolveWorkspaceIndexStrict by ID failed: idx=%d err=%v", idx, err)
	}
	if idx, err := st.ResolveTabIndexStrict(0, "2"); err != nil || idx != 1 {
		t.Fatalf("ResolveTabIndexStrict by 1-based index failed: idx=%d err=%v", idx, err)
	}
}

func TestBuildLSSnapshotIncludesUnmountedAndSanitizeStatusMsg(t *testing.T) {
	st := NewAppState()
	parent := "t1"
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live", Cwd: "/tmp/ws",
		Status: &hc.Status{State: "blocked", Message: "## **Allow** `rm -rf`?\nSecond line ignored"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2", State: "live", Cwd: "/tmp/kept", Argv: []string{"bash"},
	}
	st.Terminals["t3"] = &hc.Terminal{
		Address: "t3", State: "live", Parent: &parent, Cwd: "/tmp/ws", Argv: []string{"claude"},
	}
	st.AddWorkspace("demo", "/tmp/ws", "", "t1")

	// I7: SanitizeStatusMsg strips markdown emphasis/code/heading/bullet markers cleanly (including 3-byte UTF-8 bullet •).
	_, _, msg, _, _ := EffectiveTerminalStatus(st.Terminals["t1"], nil)
	if msg != "Allow rm -rf?" {
		t.Fatalf("SanitizeStatusMsg via EffectiveTerminalStatus = %q, want %q", msg, "Allow rm -rf?")
	}
	if got := SanitizeStatusMsg("• ready"); got != "ready" {
		t.Fatalf("SanitizeStatusMsg(\"• ready\") = %q (%x), want %q", got, []byte(got), "ready")
	}

	// D4: BuildLSSnapshot reports live unmounted standalone terminal t2, excluding mounted t1 and sub-agent t3.
	snap := st.BuildLSSnapshot(false)
	if len(snap.Unmounted) != 1 || snap.Unmounted[0].Terminal != "t2" {
		t.Fatalf("expected exactly unmounted [t2], got %+v", snap.Unmounted)
	}

	// D4 persistence: RestoreAndReconcileWithHerdrApp must NOT re-adopt live terminals tagged ship.detached=1,
	// even if a retained herdr-app layout document still references them.
	haDoc := json.RawMessage(`{
		"spaces": [{
			"id": "sp1", "name": "ws", "folder": "/tmp/ws",
			"tabs": [
				{"id": "tb1", "name": "one", "root": {"id": "b1", "type": "block", "content": {"terminal": "t1"}}},
				{"id": "tb2", "name": "two", "root": {"id": "b2", "type": "block", "content": {"terminal": "t2"}}}
			]
		}]
	}`)
	st2 := NewAppState()
	st2.RestoreAndReconcileWithHerdrApp(nil, map[string]json.RawMessage{"": haDoc}, []hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/tmp/ws"},
		{Address: "t2", State: "live", Cwd: "/tmp/ws", Labels: map[string]string{"ship.detached": "1"}},
	})
	if _, _, mounted := st2.FindPaneByTerminal("t2"); mounted {
		t.Fatalf("RestoreAndReconcileWithHerdrApp erroneously re-adopted ship.detached=1 terminal t2")
	}
	snap2 := st2.BuildLSSnapshot(false)
	if len(snap2.Unmounted) != 1 || snap2.Unmounted[0].Terminal != "t2" {
		t.Fatalf("expected detached t2 to remain unmounted after restore, got %+v", snap2.Unmounted)
	}
}

func TestMoveTabInWorkspaceAndMoveWorkspaceTo(t *testing.T) {
	st := NewAppState()
	st.AddWorkspace("wsA", "/tmp/a", "", "t1")
	st.AddTab(0, "tab2", "t2")
	st.AddTab(0, "tab3", "t3")
	st.Workspaces[0].Tabs[0].Name = "tab1"
	st.AddWorkspace("wsB", "/tmp/b", "", "t4")
	st.AddWorkspace("wsC", "/tmp/c", "", "t5")

	// Start on wsA (idx 0), active tab 0 ("tab1"), selected tab 1 ("tab2"), last focused tab 2 ("tab3").
	st.SwitchWorkspace(0)
	st.SwitchTab(0)
	st.SelectedWorkspace = 0
	st.SelectedSpaceTab = 1
	st.LastFocused = &PaneLocation{WorkspaceIdx: 0, TabIdx: 2, PaneID: 1}
	st.StateDirty = false

	// No-op / invalid bounds must return false and leave StateDirty untouched.
	if st.MoveTabInWorkspace(0, 1, 1) || st.MoveTabInWorkspace(0, -1, 1) || st.MoveTabInWorkspace(0, 0, 9) || st.MoveTabInWorkspace(9, 0, 1) {
		t.Fatalf("expected invalid/no-op MoveTabInWorkspace calls to return false")
	}
	if st.MoveWorkspaceTo(0, 0) || st.MoveWorkspaceTo(-1, 1) || st.MoveWorkspaceTo(0, 9) {
		t.Fatalf("expected invalid/no-op MoveWorkspaceTo calls to return false")
	}
	if st.StateDirty {
		t.Fatalf("no-op moves must not mark StateDirty")
	}

	// Move tab 0 ("tab1") -> index 2: order becomes [tab2, tab3, tab1].
	if !st.MoveTabInWorkspace(0, 0, 2) {
		t.Fatalf("MoveTabInWorkspace(0, 0, 2) failed")
	}
	ws0 := st.Workspaces[0]
	gotTabs := []string{ws0.Tabs[0].Name, ws0.Tabs[1].Name, ws0.Tabs[2].Name}
	if gotTabs[0] != "tab2" || gotTabs[1] != "tab3" || gotTabs[2] != "tab1" {
		t.Fatalf("unexpected tab order after forward move: %v", gotTabs)
	}
	if ws0.ActiveTab != 2 || st.SelectedSpaceTab != 0 || st.LastFocused.TabIdx != 1 || !st.StateDirty {
		t.Fatalf("indices not remapped after forward tab move: active=%d selTab=%d lastTab=%d dirty=%v",
			ws0.ActiveTab, st.SelectedSpaceTab, st.LastFocused.TabIdx, st.StateDirty)
	}

	// Move tab 2 ("tab1") -> index 0: order returns to [tab1, tab2, tab3].
	if !st.MoveTabInWorkspace(0, 2, 0) {
		t.Fatalf("MoveTabInWorkspace(0, 2, 0) failed")
	}
	if ws0.Tabs[0].Name != "tab1" || ws0.Tabs[1].Name != "tab2" || ws0.Tabs[2].Name != "tab3" {
		t.Fatalf("unexpected tab order after backward move: %+v", ws0.Tabs)
	}
	if ws0.ActiveTab != 0 || st.SelectedSpaceTab != 1 || st.LastFocused.TabIdx != 2 {
		t.Fatalf("indices not remapped after backward tab move: active=%d selTab=%d lastTab=%d",
			ws0.ActiveTab, st.SelectedSpaceTab, st.LastFocused.TabIdx)
	}

	// Move workspace 0 ("wsA") -> index 2: order becomes [wsB, wsC, wsA].
	st.ActiveWorkspace = 0
	st.SelectedWorkspace = 1
	st.LastFocused = &PaneLocation{WorkspaceIdx: 2, TabIdx: 0, PaneID: 1}
	st.ToggleWorkspaceExpanded(st.Workspaces[0].ID)
	expandedID := st.Workspaces[0].ID
	if !st.MoveWorkspaceTo(0, 2) {
		t.Fatalf("MoveWorkspaceTo(0, 2) failed")
	}
	if st.Workspaces[0].Name != "wsB" || st.Workspaces[1].Name != "wsC" || st.Workspaces[2].Name != "wsA" {
		t.Fatalf("unexpected workspace order after forward move: %s, %s, %s",
			st.Workspaces[0].Name, st.Workspaces[1].Name, st.Workspaces[2].Name)
	}
	if st.ActiveWorkspace != 2 || st.SelectedWorkspace != 0 || st.LastFocused.WorkspaceIdx != 1 {
		t.Fatalf("indices not remapped after forward workspace move: active=%d sel=%d last=%d",
			st.ActiveWorkspace, st.SelectedWorkspace, st.LastFocused.WorkspaceIdx)
	}
	if !st.IsWorkspaceExpanded(expandedID) {
		t.Fatalf("expected expanded state keyed by ws.ID to follow moved workspace")
	}

	// Move workspace 2 ("wsA") -> index 1: order becomes [wsB, wsA, wsC].
	if !st.MoveWorkspaceTo(2, 1) {
		t.Fatalf("MoveWorkspaceTo(2, 1) failed")
	}
	if st.Workspaces[0].Name != "wsB" || st.Workspaces[1].Name != "wsA" || st.Workspaces[2].Name != "wsC" {
		t.Fatalf("unexpected workspace order after backward move: %s, %s, %s",
			st.Workspaces[0].Name, st.Workspaces[1].Name, st.Workspaces[2].Name)
	}
	if st.ActiveWorkspace != 1 || st.SelectedWorkspace != 0 || st.LastFocused.WorkspaceIdx != 2 {
		t.Fatalf("indices not remapped after backward workspace move: active=%d sel=%d last=%d",
			st.ActiveWorkspace, st.SelectedWorkspace, st.LastFocused.WorkspaceIdx)
	}
}

func TestBoardColumnsAndSnoozeSettleShelf(t *testing.T) {
	now := time.Unix(1800000000, 0)
	futureStr := "1800003600"
	pastStr := "1799990000"

	// 1. ParseSnoozeLabel & IsTerminalSettled semantics (including auto-unsnooze on blocked/error).
	tSnoozed := &hc.Terminal{Address: "t1", Labels: map[string]string{"ship.snooze_until": futureStr}}
	if sn, until, mode := ParseSnoozeLabel(tSnoozed, "done", now); !sn || until != 1800003600 || mode != "until" {
		t.Fatalf("expected future snooze on done, got sn=%v until=%d mode=%q", sn, until, mode)
	}
	if sn, until, mode := ParseSnoozeLabel(&hc.Terminal{Labels: map[string]string{"ship.snooze_until": "15m:" + futureStr}}, "done", now); !sn || until != 1800003600 || mode != "15m" {
		t.Fatalf("expected 15m-prefixed snooze on done, got sn=%v until=%d mode=%q", sn, until, mode)
	}
	if sn, until, mode := ParseSnoozeLabel(&hc.Terminal{Labels: map[string]string{"ship.snooze_until": "1h:" + futureStr}}, "done", now); !sn || until != 1800003600 || mode != "1h" {
		t.Fatalf("expected 1h-prefixed snooze on done, got sn=%v until=%d mode=%q", sn, until, mode)
	}
	if sn, _, _ := ParseSnoozeLabel(tSnoozed, "blocked", now); sn {
		t.Fatalf("blocked terminal must never be snoozed")
	}
	if sn, _, _ := ParseSnoozeLabel(&hc.Terminal{Labels: map[string]string{"ship.snooze_until": pastStr}}, "done", now); sn {
		t.Fatalf("expired snooze must not report snoozed")
	}
	tChange := &hc.Terminal{Labels: map[string]string{"ship.snooze_until": "change:done"}}
	if sn, _, mode := ParseSnoozeLabel(tChange, "done", now); !sn || mode != "change" {
		t.Fatalf("expected change:done snoozed on done, got sn=%v mode=%q", sn, mode)
	}
	if sn, _, _ := ParseSnoozeLabel(tChange, "working", now); sn {
		t.Fatalf("expected change:done auto-unsnoozed on working")
	}
	tSettled := &hc.Terminal{Labels: map[string]string{"ship.settled": "1"}}
	if !IsTerminalSettled(tSettled, "done") || IsTerminalSettled(tSettled, "working") || IsTerminalSettled(tSettled, "blocked") {
		t.Fatalf("unexpected IsTerminalSettled behavior")
	}

	// 2. BuildBoardColumns & HERD SHELVED group folding.
	st := NewAppState()
	st.AddWorkspace("repo", "/tmp/repo", "", "t1")
	st.AddTab(0, "work", "t2")
	st.AddTab(0, "done", "t3")
	st.AddTab(0, "settled", "t4")
	st.AddTab(0, "shell", "t5")
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Status: &hc.Status{State: "blocked", App: "claude", Message: "Allow tool?"}}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Status: &hc.Status{State: "working", App: "codex"}}
	st.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Status: &hc.Status{State: "done", App: "agy"}}
	st.Terminals["t4"] = &hc.Terminal{Address: "t4", State: "live", Status: &hc.Status{State: "done", App: "claude"}, Labels: map[string]string{"ship.settled": "1"}}
	st.Terminals["t5"] = &hc.Terminal{Address: "t5", State: "live", Argv: []string{"/bin/bash"}}

	cols, shelved := st.BuildBoardColumns(now, false, false)
	if shelved != 1 {
		t.Fatalf("expected 1 shelved agent, got %d", shelved)
	}
	if len(cols[0].Entries) != 1 || cols[0].Entries[0].TerminalAddr != "t1" ||
		len(cols[1].Entries) != 1 || cols[1].Entries[0].TerminalAddr != "t2" ||
		len(cols[2].Entries) != 1 || cols[2].Entries[0].TerminalAddr != "t3" ||
		len(cols[3].Entries) != 0 {
		t.Fatalf("unexpected board columns (showShelved=false, showAll=false): %d/%d/%d/%d",
			len(cols[0].Entries), len(cols[1].Entries), len(cols[2].Entries), len(cols[3].Entries))
	}

	colsWithShelf, _ := st.BuildBoardColumns(now, true, true)
	if len(colsWithShelf[2].Entries) != 2 || len(colsWithShelf[3].Entries) != 1 {
		t.Fatalf("expected settled t4 in Done and bash t5 in Idle when showShelved=true, showAll=true; got done=%d idle=%d",
			len(colsWithShelf[2].Entries), len(colsWithShelf[3].Entries))
	}

	// HERD sidebar folds t4 into collapsed SHELVED group by default, expanding via ToggleSidebarGroupCollapse("shelf").
	rows1, entries1 := st.SidebarLowerRows()
	foundShelfHdr := false
	for _, r := range rows1 {
		if r.Kind == SidebarRowGroupHeader && r.GroupKey == "shelf" && r.Collapsed && r.GroupCount == 1 {
			foundShelfHdr = true
		}
	}
	if !foundShelfHdr {
		t.Fatalf("expected collapsed SHELVED header in HERD rows: %+v", rows1)
	}
	for _, e := range entries1 {
		if e.TerminalAddr == "t4" {
			t.Fatalf("expected settled t4 hidden while SHELVED group collapsed")
		}
	}
	st.ToggleSidebarGroupCollapse("shelf")
	_, entries2 := st.SidebarLowerRows()
	foundT4 := false
	for _, e := range entries2 {
		if e.TerminalAddr == "t4" && e.Settled {
			foundT4 = true
		}
	}
	if !foundT4 {
		t.Fatalf("expected settled t4 visible after expanding SHELVED group")
	}

	// Unread synthetic error notification (e.g. failed first_message) on an idle agent surfaces in Needs You.
	st.AddTab(0, "idle-agent", "t6")
	st.Terminals["t6"] = &hc.Terminal{Address: "t6", State: "live", Status: &hc.Status{State: "idle", App: "claude"}}
	loc6, _, _ := st.FindPaneByTerminal("t6")
	st.PushNotification(loc6, "error", "Task not sent (trust dialog)")
	colsNotif, _ := st.BuildBoardColumns(now, false, false)
	foundT6 := false
	for _, e := range colsNotif[0].Entries {
		if e.TerminalAddr == "t6" && e.Message == "Task not sent (trust dialog)" && e.Unseen {
			foundT6 = true
		}
	}
	if !foundT6 {
		t.Fatalf("expected unread error notification on idle agent t6 to surface in Needs You, got %+v", colsNotif[0].Entries)
	}
}
