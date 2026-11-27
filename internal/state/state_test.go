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
