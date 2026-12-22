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
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func TestStackMiniTabsActionsPersistenceAndControl(t *testing.T) {
	ctx := context.Background()
	a, sim := newOfflineDesktopTestApp(t, 120, 36)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo", Title: "agent-one"}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/repo", Title: "agent-two"}
	a.state.QueuedCounts = map[string]int{"t2": 2}
	ws := a.state.CurrentWorkspace()
	tab := ws.Tabs[0]
	p1ID := tab.Layout.Focus
	tab.Panes[p1ID].TerminalAddr = "t1"
	p2 := a.state.StackNewPaneWithFocus(0, 0, p1ID, "t2", false)
	p3 := a.state.StackNewWidgetWithFocus(0, 0, p1ID, state.WidgetFiles, false)
	if p2 == nil || p3 == nil {
		t.Fatalf("expected stacked terminal and widget panes")
	}
	a.renderNow()

	// 1. Only active member (p1ID) is emitted in geom.Panes; mini-tabs & ⤢ ⋮ × controls rendered.
	tabPaneCount := 0
	for _, pr := range a.geom.Panes {
		if !state.IsDockPaneID(pr.ID) {
			tabPaneCount++
			if pr.ID != p1ID {
				t.Fatalf("expected only active stack member p%d in geom.Panes, got p%d", p1ID, pr.ID)
			}
		}
	}
	if tabPaneCount != 1 {
		t.Fatalf("expected 1 visible tab pane for stacked tile, got %d", tabPaneCount)
	}
	if len(a.geom.StackTabHits) != 3 {
		t.Fatalf("expected 3 StackTabHits, got %+v", a.geom.StackTabHits)
	}
	var hdr strings.Builder
	for x := 0; x < 120; x++ {
		r, _, _, _ := sim.GetContent(x, a.geom.StackTabHits[0].Rect.Y)
		hdr.WriteRune(r)
	}
	hdrLine := hdr.String()
	for _, want := range []string{"agent-one", "agent-two", "[✉ 2]", "Files", "⋮", "×"} {
		if !strings.Contains(hdrLine, want) {
			t.Errorf("stacked header missing %q:\n%q", want, hdrLine)
		}
	}

	// 2. Clicking p2's mini-tab switches Active and focuses p2.
	p2Hit := a.geom.StackTabHits[1]
	a.handleMouse(ctx, tcell.NewEventMouse(p2Hit.Rect.X+1, p2Hit.Rect.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(p2Hit.Rect.X+1, p2Hit.Rect.Y, tcell.ButtonNone, tcell.ModNone))
	if tab.Layout.Focus != p2.ID {
		t.Fatalf("clicking mini-tab must focus p%d, got p%d", p2.ID, tab.Layout.Focus)
	}

	// 3. Control ops: pane.unstack, pane.stack, pane.split (stack:true, widget:"changes").
	unResp := a.handleControlDo(ctx, control.Request{Op: "do", Command: "pane.unstack", Args: map[string]any{
		"pane":      fmt.Sprintf("p%d", p2.ID),
		"direction": "vertical",
	}})
	if !unResp.OK {
		t.Fatalf("pane.unstack failed: %+v", unResp)
	}
	if peers, _ := tab.Layout.StackPeers(p2.ID); len(peers) != 0 {
		t.Fatalf("expected p2 unstacked, got peers=%v", peers)
	}
	stResp := a.handleControlDo(ctx, control.Request{Op: "do", Command: "pane.stack", Args: map[string]any{
		"pane":   fmt.Sprintf("p%d", p2.ID),
		"target": fmt.Sprintf("p%d", p1ID),
	}})
	if !stResp.OK {
		t.Fatalf("pane.stack failed: %+v", stResp)
	}
	if peers, _ := tab.Layout.StackPeers(p2.ID); len(peers) != 3 {
		t.Fatalf("expected 3 panes in stack after pane.stack, got %v", peers)
	}
	spResp := a.handleControlDo(ctx, control.Request{Op: "do", Command: "pane.split", Args: map[string]any{
		"pane":   fmt.Sprintf("p%d", p1ID),
		"stack":  true,
		"widget": "changes",
		"focus":  false,
	}})
	if !spResp.OK {
		t.Fatalf("pane.split --stack --widget failed: %+v", spResp)
	}
	if tab.Layout.PaneCount() != 4 {
		t.Fatalf("expected 4 panes in stack after widget stack split, got %d", tab.Layout.PaneCount())
	}

	// 4. Persistence round-trip uses SchemaVersion 2 when stacks exist (M1),
	// and prunes dead terminal inside Stack while keeping surviving siblings.
	doc := a.state.ExportDoc()
	if doc.SchemaVersion != 2 {
		t.Fatalf("expected SchemaVersion=2 for stacked layout, got %d", doc.SchemaVersion)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal doc: %v", err)
	}
	st2 := state.NewAppState()
	st2.RestoreAndReconcileWithHerdrApp(raw, nil, []hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/srv/repo"},
		// t2 omitted (dead) -> must be pruned while t1 + Files + Changes survive!
	})
	if len(st2.Workspaces) != 1 || len(st2.Workspaces[0].Tabs) != 1 {
		t.Fatalf("expected restored workspace & tab, got %+v", st2.Workspaces)
	}
	rtTab := st2.Workspaces[0].Tabs[0]
	if rtTab.Layout.PaneCount() != 3 {
		t.Fatalf("expected 3 surviving stacked panes after pruning dead t2, got %d", rtTab.Layout.PaneCount())
	}

	// 5. Clicking × on stacked header closes only the active stacked member.
	tab.Layout.SetFocus(p2.ID)
	a.renderNow()
	var closeHit *struct{ X, Y int }
	for _, h := range a.geom.PaneActionHits {
		if h.Action == "close" && h.PaneID == p2.ID {
			pt := struct{ X, Y int }{h.Rect.X, h.Rect.Y}
			closeHit = &pt
			break
		}
	}
	if closeHit == nil {
		t.Fatalf("expected close action hit on stacked header, got %+v", a.geom.PaneActionHits)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(closeHit.X, closeHit.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(closeHit.X, closeHit.Y, tcell.ButtonNone, tcell.ModNone))
	if tab.Layout.Contains(p2.ID) || !tab.Layout.Contains(p1ID) {
		t.Fatalf("expected × to close only p%d leaving p%d intact, panes=%v", p2.ID, p1ID, tab.Layout.PaneIDs())
	}

	// 6. Recipe validation accepts split = "stack".
	rec := config.RecipeConfig{
		Name: "stacked-dev",
		Tabs: []config.RecipeTabConfig{{
			Name: "main",
			Panes: []config.RecipePaneConfig{
				{Agent: "claude"},
				{Widget: "files", Split: "stack", Target: 0},
			},
		}},
	}.Normalize()
	if err := rec.Validate(); err != nil {
		t.Fatalf("expected split=stack recipe valid, got %v", err)
	}

	// 7. H1 app-level regression: 3-member stack [t1, t2, t3], click t3 then t2, close focused ->
	// FocusedPane must match the visible active stack member.
	a2, _ := newOfflineDesktopTestApp(t, 120, 36)
	if docPlain := a2.state.ExportDoc(); docPlain.SchemaVersion != 1 {
		t.Fatalf("expected SchemaVersion=1 for non-stacked layout, got %d", docPlain.SchemaVersion)
	}
	a2.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	a2.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/repo"}
	a2.state.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/repo"}
	t2 := a2.state.CurrentWorkspace().Tabs[0]
	id1 := t2.Layout.Focus
	t2.Panes[id1].TerminalAddr = "t1"
	id2 := a2.state.StackNewPaneWithFocus(0, 0, id1, "t2", false).ID
	id3 := a2.state.StackNewPaneWithFocus(0, 0, id1, "t3", false).ID
	a2.renderNow()
	// Click mini-tab id3, render, then click mini-tab id2.
	if len(a2.geom.StackTabHits) != 3 {
		t.Fatalf("expected 3 StackTabHits before clicking id3, got %+v", a2.geom.StackTabHits)
	}
	hit3 := a2.geom.StackTabHits[2].Rect
	a2.handleMouse(ctx, tcell.NewEventMouse(hit3.X+1, hit3.Y, tcell.Button1, tcell.ModNone))
	a2.handleMouse(ctx, tcell.NewEventMouse(hit3.X+1, hit3.Y, tcell.ButtonNone, tcell.ModNone))
	a2.renderNow()
	if t2.Layout.Focus != id3 || len(a2.geom.StackTabHits) != 3 {
		t.Fatalf("expected id3 (%d) focused with 3 hits, got focus=%d hits=%+v", id3, t2.Layout.Focus, a2.geom.StackTabHits)
	}
	hit2 := a2.geom.StackTabHits[1].Rect
	a2.handleMouse(ctx, tcell.NewEventMouse(hit2.X+1, hit2.Y, tcell.Button1, tcell.ModNone))
	a2.handleMouse(ctx, tcell.NewEventMouse(hit2.X+1, hit2.Y, tcell.ButtonNone, tcell.ModNone))
	a2.renderNow()
	if t2.Layout.Focus != id2 {
		t.Fatalf("expected id2 (%d) focused before close, got %d", id2, t2.Layout.Focus)
	}
	a2.closeFocusedPaneNow(ctx, true)
	a2.renderNow()
	_, _, fp := a2.state.FocusedPane()
	visibleID := t2.Layout.Root.ActivePane()
	if fp == nil || fp.ID != visibleID || fp.ID == id2 || fp.ID == id3 {
		t.Fatalf("H1 regression: FocusedPane=%v visibleActive=%d (id1=%d id2=%d id3=%d)", fp, visibleID, id1, id2, id3)
	}

	// 8. M2 control RPC: pane.stack / pane.unstack on a background pane keep focus put by default.
	id4 := a2.state.SplitPaneWithFocus(0, 0, id1, "vertical", "t4", false).ID
	a2.state.Terminals["t4"] = &hc.Terminal{Address: "t4", State: "live", Cwd: "/srv/repo"}
	if t2.Layout.Focus != id1 {
		t.Fatalf("expected id1 focused before background stack, got %d", t2.Layout.Focus)
	}
	bgStack := a2.handleControlDo(ctx, control.Request{Op: "do", Command: "pane.stack", Args: map[string]any{
		"pane":   fmt.Sprintf("p%d", id4),
		"target": fmt.Sprintf("p%d", id1),
	}})
	if !bgStack.OK || t2.Layout.Focus != id1 {
		t.Fatalf("background pane.stack stole focus or failed: resp=%+v focus=%d want=%d", bgStack, t2.Layout.Focus, id1)
	}
	bgUnstack := a2.handleControlDo(ctx, control.Request{Op: "do", Command: "pane.unstack", Args: map[string]any{
		"pane": fmt.Sprintf("p%d", id4),
	}})
	if !bgUnstack.OK || t2.Layout.Focus != id1 {
		t.Fatalf("background pane.unstack stole focus or failed: resp=%+v focus=%d want=%d", bgUnstack, t2.Layout.Focus, id1)
	}

	// 9. r107c H1 regression: clicking pane:stack_next and pane:unstack chips in ModalPaneList
	// via handleMouse must dispatch cleanly and mutate the stack.
	a2.state.QueuedCounts = map[string]int{"t1": 2}
	t2.Panes[id1].LastAgent = &state.PersistedAgentSession{AgentKey: "agy", SessionID: "s1"}
	a2.openPaneListModal(id1)
	a2.renderNow()
	findModalBtn := func(id string) (struct{ X, Y int }, bool) {
		for _, b := range a2.geom.Modal.Buttons {
			if b.ID == id {
				return struct{ X, Y int }{b.Rect.X + 1, b.Rect.Y}, true
			}
		}
		return struct{ X, Y int }{}, false
	}
	nextPt, ok := findModalBtn("pane:stack_next")
	if !ok {
		t.Fatalf("expected pane:stack_next button in ModalPaneList, got %+v", a2.geom.Modal.Buttons)
	}
	a2.handleMouse(ctx, tcell.NewEventMouse(nextPt.X, nextPt.Y, tcell.Button1, tcell.ModNone))
	a2.handleMouse(ctx, tcell.NewEventMouse(nextPt.X, nextPt.Y, tcell.ButtonNone, tcell.ModNone))
	if t2.Layout.Focus == id1 {
		t.Fatalf("clicking pane:stack_next did not cycle stack focus away from id1 (%d)", id1)
	}
	a2.openPaneListModal(t2.Layout.Focus)
	a2.renderNow()
	unstackPt, ok := findModalBtn("pane:unstack")
	if !ok {
		t.Fatalf("expected pane:unstack button in ModalPaneList, got %+v", a2.geom.Modal.Buttons)
	}
	prevFocused := t2.Layout.Focus
	a2.handleMouse(ctx, tcell.NewEventMouse(unstackPt.X, unstackPt.Y, tcell.Button1, tcell.ModNone))
	a2.handleMouse(ctx, tcell.NewEventMouse(unstackPt.X, unstackPt.Y, tcell.ButtonNone, tcell.ModNone))
	if peers, _ := t2.Layout.StackPeers(prevFocused); len(peers) != 0 {
		t.Fatalf("clicking pane:unstack did not unstack p%d, peers=%v", prevFocused, peers)
	}
}
