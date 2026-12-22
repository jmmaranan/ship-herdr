package layout

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBSPStackLifecycleNormalizeAndJSON(t *testing.T) {
	tl, p1 := NewTileLayout()
	rawPlain, err := json.Marshal(tl)
	if err != nil {
		t.Fatalf("marshal plain: %v", err)
	}
	if strings.Contains(string(rawPlain), `"stack"`) || strings.Contains(string(rawPlain), `"active"`) {
		t.Fatalf("plain leaf JSON must stay SchemaVersion 1 clean (no stack/active): %s", rawPlain)
	}

	// Add p2 and p3 onto p1's tile.
	p2 := tl.AddToStack(p1)
	p3 := tl.AddToStack(p1)
	if p2 == 0 || p3 == 0 {
		t.Fatalf("expected non-zero stacked PaneIDs: p2=%v p3=%v", p2, p3)
	}
	if tl.PaneCount() != 3 {
		t.Fatalf("expected PaneCount=3, got %d", tl.PaneCount())
	}
	if got := tl.PaneIDs(); len(got) != 3 || got[0] != p1 || got[1] != p2 || got[2] != p3 {
		t.Fatalf("unexpected PaneIDs: %v", got)
	}
	if !tl.Contains(p2) || !tl.Contains(p3) {
		t.Fatalf("expected Contains true for all stack members")
	}

	// Focusing any member selects it as Active and emits 1 PaneRect with StackPanes/StackActive.
	if !tl.SetFocus(p2) {
		t.Fatalf("SetFocus(p2) failed")
	}
	area := Rect{X: 0, Y: 0, W: 100, H: 30}
	rects := tl.ComputePanesWithGap(area, false, 1, 1)
	if len(rects) != 1 || rects[0].ID != p2 || !rects[0].IsFocused || rects[0].StackActive != 1 || len(rects[0].StackPanes) != 3 {
		t.Fatalf("unexpected unzoomed stack rect: %+v", rects)
	}
	zRects := tl.ComputePanesWithGap(area, true, 1, 1)
	if len(zRects) != 1 || zRects[0].ID != p2 || zRects[0].StackActive != 1 || len(zRects[0].StackPanes) != 3 {
		t.Fatalf("unexpected zoomed stack rect: %+v", zRects)
	}

	// CycleStack wraps cleanly.
	if next := tl.CycleStack(p2, 1); next != p3 || tl.Focus != p3 {
		t.Fatalf("expected CycleStack(+1) -> p3 (%v), got %v focus=%v", p3, next, tl.Focus)
	}
	if next := tl.CycleStack(p3, 1); next != p1 || tl.Focus != p1 {
		t.Fatalf("expected CycleStack(+1) wrap -> p1 (%v), got %v focus=%v", p1, next, tl.Focus)
	}

	// SplitPane preserves the stack intact inside First sibling.
	p4 := tl.SplitPane(p2, SplitVertical, 0.5)
	if p4 == 0 || tl.PaneCount() != 4 {
		t.Fatalf("expected SplitPane on stack to keep 4 panes, p4=%v count=%d", p4, tl.PaneCount())
	}
	if peers, _ := tl.StackPeers(p1); len(peers) != 3 {
		t.Fatalf("expected stack to remain intact with 3 members, got %v", peers)
	}

	// SwapPanes within stack keeps Active tracking focused member.
	tl.SetFocus(p1)
	if !tl.SwapPanes(p1, p3) {
		t.Fatalf("SwapPanes(p1, p3) failed")
	}
	if peers, act := tl.StackPeers(p1); peers[0] != p3 || peers[2] != p1 || act != 2 {
		t.Fatalf("expected swapped stack [p3,p2,p1] active=2, got %v act=%d", peers, act)
	}

	// UnstackPane pulls p2 out into a horizontal split.
	if !tl.UnstackPane(p2, SplitHorizontal) {
		t.Fatalf("UnstackPane(p2) failed")
	}
	if peers, _ := tl.StackPeers(p2); len(peers) != 0 {
		t.Fatalf("expected unstacked p2 to leave stack, got peers=%v", peers)
	}
	if peers, _ := tl.StackPeers(p1); len(peers) != 2 {
		t.Fatalf("expected remaining stack [p3,p1], got %v", peers)
	}

	// StackWith moves p4 onto p3/p1 stack.
	if !tl.StackWith(p1, p4) {
		t.Fatalf("StackWith(p1, p4) failed")
	}
	if peers, _ := tl.StackPeers(p4); len(peers) != 3 {
		t.Fatalf("expected 3-pane stack after StackWith, got %v", peers)
	}

	// ClosePane removes members and collapses a 2-pane stack back to a plain leaf.
	if !tl.ClosePane(p4) || !tl.ClosePane(p3) {
		t.Fatalf("expected ClosePane on stack members to succeed")
	}
	if peers, _ := tl.StackPeers(p1); len(peers) != 0 {
		t.Fatalf("expected 1-item stack collapsed to plain leaf, got peers=%v", peers)
	}
	if !tl.ClosePane(p2) {
		t.Fatalf("expected ClosePane(p2) to succeed")
	}
	rawFinal, err := json.Marshal(tl)
	if err != nil {
		t.Fatalf("marshal final: %v", err)
	}
	if strings.Contains(string(rawFinal), `"stack"`) || strings.Contains(string(rawFinal), `"active"`) {
		t.Fatalf("collapsed single-leaf JSON must omit stack/active: %s", rawFinal)
	}

	// NormalizeTree collapses persisted 1-element Stack to plain leaf.
	tl.Root = &Node{Stack: []PaneID{p1}, Active: 4}
	NormalizeTree(tl.Root)
	if tl.Root.Pane != p1 || len(tl.Root.Stack) != 0 || tl.Root.Active != 0 {
		t.Fatalf("expected NormalizeTree to collapse 1-element stack, got %+v", tl.Root)
	}
}

func TestBSPStackCloseFocusAndPresetsAndNoFocus(t *testing.T) {
	// H1: 3-member stack [A, B, C], focus C -> B, ClosePane(B) must keep Focus == visible Active member.
	tl, a := NewTileLayout()
	b := tl.AddToStack(a)
	c := tl.AddToStack(a)
	tl.SetFocus(a)
	tl.CycleStack(a, -1) // -> c
	tl.CycleStack(c, -1) // -> b (PrevFocus = c)
	if !tl.ClosePane(b) {
		t.Fatalf("ClosePane(b) failed")
	}
	rects := tl.ComputePanesWithGap(Rect{X: 0, Y: 0, W: 100, H: 30}, false, 1, 1)
	if len(rects) != 1 || rects[0].ID != tl.Focus || !rects[0].IsFocused {
		t.Fatalf("H1 violation after ClosePane(b): focus=%d rects=%+v", tl.Focus, rects)
	}

	// H1: SyncStackToFocus aligns desynced Active with Focus.
	tl.Root.Active = 1
	tl.Focus = a
	tl.SyncStackToFocus()
	if tl.Root.Stack[tl.Root.Active] != a {
		t.Fatalf("expected SyncStackToFocus to select a (%d), got active=%d stack=%v", a, tl.Root.Active, tl.Root.Stack)
	}

	// L1: presets preserve Stack tile units across all canonical layouts.
	d := tl.SplitPane(a, SplitVertical, 0.5)
	for _, preset := range AllPresets {
		tl.SetFocus(a)
		if _, ok := tl.ApplyPreset(preset); !ok {
			t.Fatalf("ApplyPreset(%q) returned false", preset)
		}
		peers, act := tl.StackPeers(a)
		if len(peers) != 2 || peers[act] != a || tl.Focus != a {
			t.Fatalf("preset %q flattened or hid stack: peers=%v act=%d focus=%d", preset, peers, act, tl.Focus)
		}
		if tl.PaneCount() != 3 || !tl.Contains(d) {
			t.Fatalf("preset %q lost panes: ids=%v", preset, tl.PaneIDs())
		}
		pr := tl.ComputePanesWithGap(Rect{X: 0, Y: 0, W: 100, H: 30}, false, 1, 1)
		if len(pr) != 2 {
			t.Fatalf("preset %q expected 2 tiles (1 stack + 1 leaf), got %d: %+v", preset, len(pr), pr)
		}
	}

	// M2: StackWithFocus / UnstackPaneWithFocus with focus=false leave Focus & Active put.
	tl.SetFocus(a)
	if !tl.StackWithFocus(a, d, false) {
		t.Fatalf("StackWithFocus(a, d, false) failed")
	}
	if tl.Focus != a {
		t.Fatalf("StackWithFocus(false) stole focus: got %d want %d", tl.Focus, a)
	}
	if peers, act := tl.StackPeers(a); len(peers) != 3 || peers[act] != a {
		t.Fatalf("StackWithFocus(false) changed visible active tab: peers=%v act=%d", peers, act)
	}
	if !tl.UnstackPaneWithFocus(d, SplitVertical, false) {
		t.Fatalf("UnstackPaneWithFocus(d, false) failed")
	}
	if tl.Focus != a {
		t.Fatalf("UnstackPaneWithFocus(false) stole focus: got %d want %d", tl.Focus, a)
	}
	if peers, act := tl.StackPeers(a); len(peers) != 2 || peers[act] != a {
		t.Fatalf("UnstackPaneWithFocus(false) hid focused member: peers=%v act=%d", peers, act)
	}
}
