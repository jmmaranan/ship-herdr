package state

import (
	"encoding/json"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
)

func TestBreakMoveAndJoinPanes(t *testing.T) {
	st := NewAppState()
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live"}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live"}
	st.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live"}

	ws1, tab1, p1 := st.AddWorkspace("alpha", "/tmp/alpha", "", "t1")
	p1.CustomName = "lead"

	// Breaking a solo pane is a no-op.
	if _, _, _, ok := st.BreakFocusedPaneToTab(); ok {
		t.Fatalf("expected breaking solo pane to return false")
	}

	// Split p1 -> p2, customize p2, enable broadcast & zoom, then break p2 into its own tab.
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")
	p2.CustomName = "worker"
	p2.LastKnownCwd = "/tmp/alpha/sub"
	tab1.Broadcast = true
	tab1.Zoomed = true

	newTab, movedPane, dstLoc, ok := st.BreakFocusedPaneToTab()
	if !ok || newTab == nil || movedPane == nil {
		t.Fatalf("BreakFocusedPaneToTab failed")
	}
	if movedPane.ID != p2.ID {
		t.Fatalf("expected PaneID %d to be preserved across break, got %d", p2.ID, movedPane.ID)
	}
	if len(ws1.Tabs) != 2 || dstLoc.TabIdx != 1 || ws1.ActiveTab != 1 {
		t.Fatalf("expected 2 tabs with active tab 1, got len=%d active=%d dst=%+v", len(ws1.Tabs), ws1.ActiveTab, dstLoc)
	}
	if tab1.Layout.PaneCount() != 1 || tab1.Broadcast || tab1.Zoomed {
		t.Fatalf("source tab should have 1 pane with broadcast/zoom cleared: count=%d broadcast=%v zoomed=%v",
			tab1.Layout.PaneCount(), tab1.Broadcast, tab1.Zoomed)
	}
	if newTab.Name != "worker" || !newTab.CustomName {
		t.Fatalf("expected broken tab to inherit pane CustomName 'worker', got %q (custom=%v)", newTab.Name, newTab.CustomName)
	}

	// Add second workspace ws2 with t3, then move p2 (solo tab in ws1) into ws2 as a new tab.
	ws2, _, p3 := st.AddWorkspace("beta", "/tmp/beta", "", "t3")
	st.SwitchWorkspace(0) // back to ws1 (active tab = index 1, p2)
	src := PaneLocation{WorkspaceIdx: 0, TabIdx: 1, PaneID: p2.ID, TerminalAddr: "t2"}
	if _, _, ok := st.MovePaneToNewTab(src, 0); ok {
		t.Fatalf("expected moving solo pane to new tab in same workspace to fail")
	}
	movedTab, moveLoc, ok := st.MovePaneToNewTab(src, 1)
	if !ok || movedTab == nil {
		t.Fatalf("MovePaneToNewTab across workspaces failed")
	}
	if len(ws1.Tabs) != 1 || len(ws2.Tabs) != 2 {
		t.Fatalf("expected ws1=1 tab, ws2=2 tabs; got ws1=%d ws2=%d", len(ws1.Tabs), len(ws2.Tabs))
	}
	if st.ActiveWorkspace != 1 || ws2.ActiveTab != 1 || moveLoc.PaneID != p2.ID {
		t.Fatalf("unexpected focus after MovePaneToNewTab: activeWS=%d activeTab=%d loc=%+v", st.ActiveWorkspace, ws2.ActiveTab, moveLoc)
	}

	// Join p1 (the sole pane in ws1!) into ws2's active tab -> ws1 should collapse cleanly and indices stay valid!
	joinLoc, ok := st.JoinPaneIntoCurrentTab(PaneLocation{WorkspaceIdx: 0, TabIdx: 0, PaneID: p1.ID, TerminalAddr: "t1"}, layout.SplitHorizontal)
	if !ok {
		t.Fatalf("JoinPaneIntoCurrentTab failed")
	}
	if len(st.Workspaces) != 1 {
		t.Fatalf("expected empty source workspace ws1 to collapse, got %d workspaces", len(st.Workspaces))
	}
	if joinLoc.WorkspaceIdx != 0 || joinLoc.TabIdx != 1 || joinLoc.PaneID != p1.ID {
		t.Fatalf("unexpected join location after workspace collapse: %+v", joinLoc)
	}
	joinedTab := st.Workspaces[0].Tabs[1]
	if joinedTab.Layout.PaneCount() != 2 || !joinedTab.Layout.Contains(p1.ID) || !joinedTab.Layout.Contains(p2.ID) {
		t.Fatalf("expected joined tab to contain p1 and p2, got %v", joinedTab.Layout.PaneIDs())
	}
	if joinedTab.Layout.Root.Dir != layout.SplitHorizontal {
		t.Fatalf("expected horizontal split on join, got %v", joinedTab.Layout.Root.Dir)
	}

	// Check BuildPaneTransferItems in both modes.
	moveItems := st.BuildPaneTransferItems("move", "")
	if len(moveItems) < 2 {
		t.Fatalf("expected break + tab targets in move items, got %+v", moveItems)
	}
	if moveItems[0].Kind != "break" {
		t.Fatalf("expected first move item to be 'break', got %+v", moveItems[0])
	}
	joinItems := st.BuildPaneTransferItems("join", "")
	if len(joinItems) != 1 || joinItems[0].PaneID != p3.ID {
		t.Fatalf("expected p3 as only joinable pane from tab 0, got %+v", joinItems)
	}
}

func TestPersistenceRoundTripPanelAndPaneState(t *testing.T) {
	st := NewAppState()
	live := []hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/tmp/proj"},
		{Address: "t2", State: "live", Cwd: "/tmp/proj"},
	}
	for i := range live {
		c := live[i]
		st.Terminals[c.Address] = &c
	}
	_, tab, p1 := st.AddWorkspace("proj", "/tmp/proj", "", "t1")
	p1.CustomName = "planner"
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")
	p2.CustomName = "runner"
	tab.Layout.Root.Ratio = 0.65
	tab.Zoomed = true

	st.SidebarVisible = false
	st.SidebarWidth = 34
	st.SidebarHeight = 12
	st.SidebarSplitRatio = 0.6
	st.SidebarPanelMode = "tabbed"
	st.PanelOrientation = "vertical"
	st.PanelSwapped = true
	st.Drawer.Open = true
	st.Drawer.PanelMode = "tabbed"
	st.Drawer.Width = 56
	st.Drawer.Height = 18
	st.Drawer.SplitRatio = 0.42

	raw, err := json.Marshal(st.ExportDoc())
	if err != nil {
		t.Fatalf("marshal ExportDoc: %v", err)
	}

	restored := NewAppState()
	restored.RestoreAndReconcile(raw, live)

	if restored.SidebarVisible != false || restored.SidebarWidth != 34 || restored.SidebarHeight != 12 {
		t.Fatalf("sidebar geometry not restored: vis=%v w=%d h=%d", restored.SidebarVisible, restored.SidebarWidth, restored.SidebarHeight)
	}
	if restored.SidebarPanelMode != "tabbed" || restored.PanelOrientation != "vertical" || !restored.PanelSwapped {
		t.Fatalf("panel layout not restored: mode=%q orient=%q swap=%v", restored.SidebarPanelMode, restored.PanelOrientation, restored.PanelSwapped)
	}
	if !restored.Drawer.Open || restored.Drawer.PanelMode != "tabbed" || restored.Drawer.Width != 56 || restored.Drawer.Height != 18 {
		t.Fatalf("drawer state not restored: %+v", restored.Drawer)
	}
	if restored.Drawer.SplitRatio != 0.42 {
		t.Fatalf("drawer split ratio not restored: got %.2f", restored.Drawer.SplitRatio)
	}
	if len(restored.Workspaces) != 1 || len(restored.Workspaces[0].Tabs) != 1 {
		t.Fatalf("expected 1 workspace / 1 tab, got %d / %v", len(restored.Workspaces), restored.Workspaces)
	}
	rt := restored.Workspaces[0].Tabs[0]
	if !rt.Zoomed || rt.Layout.Root.Ratio != 0.65 {
		t.Fatalf("expected zoomed=true and ratio=0.65, got zoomed=%v ratio=%.2f", rt.Zoomed, rt.Layout.Root.Ratio)
	}
	if rt.Panes[p1.ID] == nil || rt.Panes[p1.ID].CustomName != "planner" {
		t.Fatalf("p1 CustomName lost: %+v", rt.Panes[p1.ID])
	}
	if rt.Panes[p2.ID] == nil || rt.Panes[p2.ID].CustomName != "runner" {
		t.Fatalf("p2 CustomName lost: %+v", rt.Panes[p2.ID])
	}

	// Verify legacy v1 doc without new panel fields leaves configured defaults untouched.
	legacyJSON := `{"schema_version":1,"active_workspace":0,"sidebar_visible":true,"sidebar_width":30,"sidebar_split_ratio":0.5,"workspaces":[]}`
	legacy := NewAppState()
	legacy.PanelOrientation = "horizontal"
	legacy.PanelSwapped = true
	legacy.Drawer.Open = true
	legacy.RestoreAndReconcile(json.RawMessage(legacyJSON), live)
	if legacy.PanelOrientation != "horizontal" || !legacy.PanelSwapped || !legacy.Drawer.Open {
		t.Fatalf("legacy doc clobbered unset panel defaults: orient=%q swap=%v drawer=%v",
			legacy.PanelOrientation, legacy.PanelSwapped, legacy.Drawer.Open)
	}
}

func TestPaneOpsWithFocusPreservesActiveFocusWhenFalse(t *testing.T) {
	st := NewAppState()
	st.AddWorkspace("ws1", "/tmp/ws1", "", "t1")
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")
	ws2, tab2, p3 := st.AddWorkspace("ws2", "/tmp/ws2", "", "t3")
	if ws2 == nil || tab2 == nil || p3 == nil {
		t.Fatalf("AddWorkspace ws2 failed")
	}
	// Focus stays on ws2/t3.
	st.SwitchWorkspace(1)

	// 1. Break background pane p2 from ws1/tab0 into a new tab with focus=false -> active focus stays on ws2/p3!
	loc2 := PaneLocation{WorkspaceIdx: 0, TabIdx: 0, PaneID: p2.ID, TerminalAddr: "t2"}
	brokenTab, _, dstLoc, ok := st.BreakPaneToTabWithFocus(loc2, false)
	if !ok || brokenTab == nil {
		t.Fatalf("BreakPaneToTabWithFocus(false) failed")
	}
	_, _, curPane := st.FocusedPane()
	if st.ActiveWorkspace != 1 || curPane == nil || curPane.ID != p3.ID {
		t.Fatalf("expected focus to stay on ws2/p3, got ws=%d pane=%+v", st.ActiveWorkspace, curPane)
	}

	// 2. Move background pane p2 from ws1/brokenTab back into ws1/tab0 with focus=false -> still on ws2/p3!
	if _, ok := st.MovePaneToTabWithFocus(dstLoc, 0, 0, layout.SplitHorizontal, false); !ok {
		t.Fatalf("MovePaneToTabWithFocus(false) failed")
	}
	_, _, curPane = st.FocusedPane()
	if st.ActiveWorkspace != 1 || curPane == nil || curPane.ID != p3.ID {
		t.Fatalf("expected focus to stay on ws2/p3 after MovePaneToTabWithFocus(false), got ws=%d pane=%+v", st.ActiveWorkspace, curPane)
	}

	// 3. Move background pane p2 into a new tab in ws2 with focus=false -> still on ws2/tab0/p3!
	loc2Back := PaneLocation{WorkspaceIdx: 0, TabIdx: 0, PaneID: p2.ID, TerminalAddr: "t2"}
	if _, _, ok := st.MovePaneToNewTabWithFocus(loc2Back, 1, false); !ok {
		t.Fatalf("MovePaneToNewTabWithFocus(false) failed")
	}
	_, curTab, curPane := st.FocusedPane()
	if st.ActiveWorkspace != 1 || curTab != tab2 || curPane == nil || curPane.ID != p3.ID {
		t.Fatalf("expected focus to stay on ws2/tab0/p3 after MovePaneToNewTabWithFocus(false), got ws=%d tab=%+v pane=%+v", st.ActiveWorkspace, curTab, curPane)
	}
}
