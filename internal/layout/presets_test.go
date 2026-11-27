package layout

import (
	"math"
	"sort"
	"testing"
)

func sortedIDs(ids []PaneID) []PaneID {
	cp := append([]PaneID(nil), ids...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	return cp
}

func assertSamePaneSet(t *testing.T, got, want []PaneID) {
	t.Helper()
	g := sortedIDs(got)
	w := sortedIDs(want)
	if len(g) != len(w) {
		t.Fatalf("pane count mismatch: got %v, want %v", g, w)
	}
	for i := range g {
		if g[i] != w[i] {
			t.Fatalf("pane set mismatch: got %v, want %v", g, w)
		}
	}
}

func TestNormalizePreset(t *testing.T) {
	cases := map[string]string{
		"equalize":        PresetEqualize,
		"eq":              PresetEqualize,
		"balance":         PresetEqualize,
		"even-horizontal": PresetEvenHorizontal,
		"even-h":          PresetEvenHorizontal,
		"cols":            PresetEvenHorizontal,
		"even-vertical":   PresetEvenVertical,
		"even-v":          PresetEvenVertical,
		"rows":            PresetEvenVertical,
		"main-left":       PresetMainLeft,
		"main-v":          PresetMainLeft,
		"main-top":        PresetMainTop,
		"main-h":          PresetMainTop,
		"tiled":           PresetTiled,
		"grid":            PresetTiled,
		"rotate-splits":   PresetRotateSplits,
		"rotate":          PresetRotateSplits,
		"flip":            PresetRotateSplits,
	}
	for in, want := range cases {
		got, ok := NormalizePreset(in)
		if !ok || got != want {
			t.Errorf("NormalizePreset(%q) = (%q, %v), want (%q, true)", in, got, ok, want)
		}
	}
	if _, ok := NormalizePreset("bogus-layout"); ok {
		t.Errorf("expected bogus-layout to fail normalization")
	}
}

func TestInsertPanePreservesIDAndRejectsDuplicate(t *testing.T) {
	tl, p1 := NewTileLayout()
	p2 := AllocPaneID()
	if !tl.InsertPane(p1, p2, SplitHorizontal, 0.5) {
		t.Fatalf("InsertPane failed")
	}
	if tl.PaneCount() != 2 || !tl.Contains(p1) || !tl.Contains(p2) {
		t.Fatalf("unexpected panes after InsertPane: %v", tl.PaneIDs())
	}
	if tl.Root.Dir != SplitHorizontal {
		t.Fatalf("expected SplitHorizontal root, got %v", tl.Root.Dir)
	}
	if tl.InsertPane(p1, p2, SplitVertical, 0.5) {
		t.Fatalf("expected duplicate InsertPane to fail")
	}
	if tl.InsertPane(p1, 0, SplitVertical, 0.5) {
		t.Fatalf("expected zero PaneID InsertPane to fail")
	}
}

func TestLayoutPresetsPreservePanesAndGeometry(t *testing.T) {
	tl, p1 := NewTileLayout()
	p2 := tl.SplitFocused(SplitVertical, 0.2)
	p3 := tl.SplitFocused(SplitVertical, 0.2)
	p4 := tl.SplitFocused(SplitHorizontal, 0.8)
	origIDs := []PaneID{p1, p2, p3, p4}
	tl.SetFocus(p3)

	area := Rect{X: 0, Y: 0, W: 120, H: 40}

	// 1. Even horizontal -> 4 equal-width columns of full height.
	canon, changed := tl.ApplyPreset("even-h")
	if !changed || canon != PresetEvenHorizontal {
		t.Fatalf("even-h failed: canon=%q changed=%v", canon, changed)
	}
	assertSamePaneSet(t, tl.PaneIDs(), origIDs)
	if tl.Focus != p3 {
		t.Fatalf("focus drifted: got %d, want %d", tl.Focus, p3)
	}
	rects := tl.ComputePanes(area, false)
	for _, r := range rects {
		if r.Rect.H != area.H {
			t.Errorf("even-h pane %d expected full height %d, got %d", r.ID, area.H, r.Rect.H)
		}
		if math.Abs(float64(r.Rect.W-29)) > 2 {
			t.Errorf("even-h pane %d unexpected width %d", r.ID, r.Rect.W)
		}
	}

	// 2. Even vertical -> 4 equal-height rows of full width.
	canon, changed = tl.ApplyPreset("even-v")
	if !changed || canon != PresetEvenVertical {
		t.Fatalf("even-v failed")
	}
	assertSamePaneSet(t, tl.PaneIDs(), origIDs)
	if tl.Focus != p3 {
		t.Fatalf("focus drifted after even-v")
	}
	rects = tl.ComputePanes(area, false)
	for _, r := range rects {
		if r.Rect.W != area.W {
			t.Errorf("even-v pane %d expected full width %d, got %d", r.ID, area.W, r.Rect.W)
		}
		if math.Abs(float64(r.Rect.H-9)) > 2 {
			t.Errorf("even-v pane %d unexpected height %d", r.ID, r.Rect.H)
		}
	}

	// 3. Main-left -> focused pane p3 on left (~60% width, full height), 3 panes stacked on right.
	canon, changed = tl.ApplyPreset("main-left")
	if !changed || canon != PresetMainLeft {
		t.Fatalf("main-left failed")
	}
	assertSamePaneSet(t, tl.PaneIDs(), origIDs)
	if tl.Focus != p3 {
		t.Fatalf("focus drifted after main-left")
	}
	rects = tl.ComputePanes(area, false)
	for _, r := range rects {
		if r.ID == p3 {
			if r.Rect.X != 0 || r.Rect.H != area.H || r.Rect.W < 65 {
				t.Errorf("main-left master pane rect unexpected: %+v", r.Rect)
			}
		} else if r.Rect.X < 65 {
			t.Errorf("main-left stack pane %d expected on right, got %+v", r.ID, r.Rect)
		}
	}

	// 4. Main-top -> focused pane p3 on top (~60% height, full width), 3 panes side-by-side on bottom.
	canon, changed = tl.ApplyPreset("main-top")
	if !changed || canon != PresetMainTop {
		t.Fatalf("main-top failed")
	}
	assertSamePaneSet(t, tl.PaneIDs(), origIDs)
	rects = tl.ComputePanes(area, false)
	for _, r := range rects {
		if r.ID == p3 {
			if r.Rect.Y != 0 || r.Rect.W != area.W || r.Rect.H < 20 {
				t.Errorf("main-top master pane rect unexpected: %+v", r.Rect)
			}
		} else if r.Rect.Y < 20 {
			t.Errorf("main-top secondary pane %d expected on bottom, got %+v", r.ID, r.Rect)
		}
	}

	// 5. Tiled -> 4 panes in balanced 2x2 grid.
	canon, changed = tl.ApplyPreset("tiled")
	if !changed || canon != PresetTiled {
		t.Fatalf("tiled failed")
	}
	assertSamePaneSet(t, tl.PaneIDs(), origIDs)
	rects = tl.ComputePanes(area, false)
	for _, r := range rects {
		if math.Abs(float64(r.Rect.W-60)) > 2 || math.Abs(float64(r.Rect.H-20)) > 2 {
			t.Errorf("tiled 2x2 pane %d unexpected rect %+v", r.ID, r.Rect)
		}
	}

	// 6. Equalize rebalances skewed ratios on existing tree.
	tl.Root.Ratio = 0.2
	tl.Root.First.Ratio = 0.8
	if !tl.Equalize() {
		t.Fatalf("Equalize failed")
	}
	if math.Abs(tl.Root.Ratio-0.5) > 0.01 || math.Abs(tl.Root.First.Ratio-0.5) > 0.01 {
		t.Fatalf("Equalize did not restore 0.5/0.5 on 2x2 tree: root=%.2f first=%.2f", tl.Root.Ratio, tl.Root.First.Ratio)
	}

	// 7. RotateSplits flips axes cleanly.
	origRootDir := tl.Root.Dir
	if !tl.RotateSplits() {
		t.Fatalf("RotateSplits failed")
	}
	if tl.Root.Dir == origRootDir {
		t.Fatalf("RotateSplits did not flip root split dir")
	}
	tl.RotateSplits()
	if tl.Root.Dir != origRootDir {
		t.Fatalf("double RotateSplits should restore original dir")
	}

	// 8. CyclePreset iterates cleanly through CyclePresets.
	last := ""
	for _, want := range CyclePresets {
		got, ok := tl.CyclePreset(last)
		if !ok || got != want {
			t.Fatalf("CyclePreset(%q) = (%q, %v), want (%q, true)", last, got, ok, want)
		}
		last = got
	}
	wrap, ok := tl.CyclePreset(last)
	if !ok || wrap != CyclePresets[0] {
		t.Fatalf("CyclePreset wrap = (%q, %v), want %q", wrap, ok, CyclePresets[0])
	}
}
