package layout

import (
	"encoding/json"
	"testing"
)

func TestTileLayoutSplitFocusNavigateSwapResizeClose(t *testing.T) {
	tl, p1 := NewTileLayout()
	if tl.PaneCount() != 1 || tl.Focus != p1 {
		t.Fatalf("unexpected initial layout: count=%d focus=%d", tl.PaneCount(), tl.Focus)
	}

	p2 := tl.SplitFocused(SplitVertical, 0.5)
	if p2 == 0 || tl.PaneCount() != 2 || tl.Focus != p2 {
		t.Fatalf("vertical split failed: p2=%d count=%d focus=%d", p2, tl.PaneCount(), tl.Focus)
	}

	p3 := tl.SplitFocused(SplitHorizontal, 0.5)
	if p3 == 0 || tl.PaneCount() != 3 || tl.Focus != p3 {
		t.Fatalf("horizontal split failed: p3=%d count=%d focus=%d", p3, tl.PaneCount(), tl.Focus)
	}

	area := Rect{X: 0, Y: 0, W: 100, H: 40}
	panes := tl.ComputePanes(area, false)
	if len(panes) != 3 {
		t.Fatalf("expected 3 panes, got %d", len(panes))
	}

	// Zoom returns only focused pane filling entire area.
	zoomed := tl.ComputePanes(area, true)
	if len(zoomed) != 1 || zoomed[0].ID != p3 || zoomed[0].Rect != area {
		t.Fatalf("zoom geometry mismatch: %+v", zoomed)
	}

	// Navigate up from p3 -> p2, left from p2 -> p1.
	if !tl.FocusDirection(area, NavUp) || tl.Focus != p2 {
		t.Fatalf("expected focus up to p2=%d, got %d", p2, tl.Focus)
	}
	if !tl.FocusDirection(area, NavLeft) || tl.Focus != p1 {
		t.Fatalf("expected focus left to p1=%d, got %d", p1, tl.Focus)
	}

	// Swap p1 with right neighbor (p2 or p3).
	if !tl.SwapDirection(area, NavRight) {
		t.Fatalf("expected swap right to succeed")
	}

	// Resize via split border path.
	splits := tl.Splits(area, false)
	if len(splits) != 2 {
		t.Fatalf("expected 2 split borders, got %d", len(splits))
	}
	if !tl.SetSplitRatio(splits[0].Path, 0.3) {
		t.Fatalf("SetSplitRatio failed")
	}
	if got := tl.Splits(area, false)[0].Ratio; got < 0.29 || got > 0.31 {
		t.Fatalf("expected ratio ~0.3, got %v", got)
	}

	// JSON round-trip.
	raw, err := json.Marshal(tl)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var restored TileLayout
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if restored.PaneCount() != 3 || restored.Focus != tl.Focus {
		t.Fatalf("restored mismatch: count=%d focus=%d", restored.PaneCount(), restored.Focus)
	}

	// Close panes back down to 1; last pane cannot be closed.
	if !tl.CloseFocused() || tl.PaneCount() != 2 {
		t.Fatalf("first close failed")
	}
	if !tl.CloseFocused() || tl.PaneCount() != 1 {
		t.Fatalf("second close failed")
	}
	if tl.CloseFocused() {
		t.Fatalf("last pane should not close")
	}
}

func TestRectInset(t *testing.T) {
	r := Rect{X: 10, Y: 5, W: 40, H: 20}

	if got, want := r.Inset(EdgesAll(1)), (Rect{X: 11, Y: 6, W: 38, H: 18}); got != want {
		t.Fatalf("EdgesAll(1): got %+v, want %+v", got, want)
	}
	if got, want := r.Inset(EdgesVH(1, 2)), (Rect{X: 12, Y: 6, W: 36, H: 18}); got != want {
		t.Fatalf("EdgesVH(1, 2): got %+v, want %+v", got, want)
	}
	if got, want := r.Inset(Edges{Top: 1, Right: 2, Bottom: 3, Left: 4}), (Rect{X: 14, Y: 6, W: 34, H: 16}); got != want {
		t.Fatalf("asymmetric Edges: got %+v, want %+v", got, want)
	}

	// Clamping negative dimensions on tiny rects.
	tiny := Rect{X: 2, Y: 3, W: 3, H: 1}
	clamped := tiny.Inset(EdgesAll(2))
	if clamped.W != 0 || clamped.H != 0 || !clamped.Empty() {
		t.Fatalf("expected clamped empty rect, got %+v", clamped)
	}
}
