package layout

import (
	"math"
	"strings"
)

// Canonical pane layout preset names.
const (
	PresetEqualize       = "equalize"
	PresetEvenHorizontal = "even-horizontal"
	PresetEvenVertical   = "even-vertical"
	PresetMainLeft       = "main-left"
	PresetMainTop        = "main-top"
	PresetTiled          = "tiled"
	PresetRotateSplits   = "rotate-splits"
)

// CyclePresets is the ordered ring cycled by ActionCyclePaneLayout (`prefix+shift+e`).
var CyclePresets = []string{
	PresetEqualize,
	PresetMainLeft,
	PresetMainTop,
	PresetTiled,
	PresetEvenHorizontal,
	PresetEvenVertical,
}

// AllPresets lists every supported canonical layout preset name.
var AllPresets = []string{
	PresetEqualize,
	PresetEvenHorizontal,
	PresetEvenVertical,
	PresetMainLeft,
	PresetMainTop,
	PresetTiled,
	PresetRotateSplits,
}

const mainPresetRatio = 0.60

// NormalizePreset resolves user-facing layout preset names and aliases to a canonical preset name.
func NormalizePreset(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "equalize", "equal", "eq", "balance", "balanced":
		return PresetEqualize, true
	case "even-horizontal", "even-h", "even_horizontal", "even_h", "horizontal", "columns", "cols":
		return PresetEvenHorizontal, true
	case "even-vertical", "even-v", "even_vertical", "even_v", "vertical", "rows", "stacked":
		return PresetEvenVertical, true
	case "main-left", "main_left", "main-vertical", "main-v", "main_v":
		return PresetMainLeft, true
	case "main-top", "main_top", "main-horizontal", "main-h", "main_h":
		return PresetMainTop, true
	case "tiled", "grid":
		return PresetTiled, true
	case "rotate-splits", "rotate_splits", "rotate", "flip", "flip-splits":
		return PresetRotateSplits, true
	default:
		return "", false
	}
}

// InsertPane inserts an existing PaneID beside target in dir without allocating a new ID.
// Returns false if target is absent, newID is 0, or newID is already present.
func (l *TileLayout) InsertPane(target, newID PaneID, dir SplitDir, ratio float64) bool {
	if l == nil || l.Root == nil || newID == 0 || l.Contains(newID) {
		return false
	}
	if dir != SplitVertical && dir != SplitHorizontal {
		dir = SplitVertical
	}
	if target == 0 || !l.Contains(target) {
		target = l.Focus
	}
	node := findNode(l.Root, target)
	if node == nil {
		return false
	}
	SyncPaneID(newID)
	*node = Node{
		Dir:    dir,
		Ratio:  clampRatio(ratio),
		First:  &Node{Pane: target},
		Second: &Node{Pane: newID},
	}
	return true
}

// ApplyPreset rearranges the BSP split tree according to a named layout preset while preserving
// every PaneID and Stack tile unit losslessly and keeping Focus on the same PaneID.
func (l *TileLayout) ApplyPreset(raw string) (string, bool) {
	canonical, ok := NormalizePreset(raw)
	if !ok || l == nil || l.Root == nil {
		return "", false
	}
	ids := l.PaneIDs()
	if len(ids) <= 1 {
		return canonical, false
	}
	focus := l.Focus
	if !l.Contains(focus) {
		focus = ids[0]
	}
	tiles := collectTileNodes(l.Root)

	switch canonical {
	case PresetEqualize:
		equalizeTree(l.Root)
		l.Focus = focus
		l.SyncStackToFocus()
		return canonical, true
	case PresetRotateSplits:
		rotateTree(l.Root)
		l.Focus = focus
		l.SyncStackToFocus()
		return canonical, true
	case PresetEvenHorizontal:
		if len(tiles) <= 1 {
			return canonical, false
		}
		l.Root = combineNodesEvenly(tiles, SplitVertical)
		l.Focus = focus
		l.SyncStackToFocus()
		return canonical, true
	case PresetEvenVertical:
		if len(tiles) <= 1 {
			return canonical, false
		}
		l.Root = combineNodesEvenly(tiles, SplitHorizontal)
		l.Focus = focus
		l.SyncStackToFocus()
		return canonical, true
	case PresetMainLeft:
		if len(tiles) <= 1 {
			return canonical, false
		}
		ordered := moveFocusNodeFirst(tiles, focus)
		l.Root = &Node{
			Dir:    SplitVertical,
			Ratio:  mainPresetRatio,
			First:  ordered[0],
			Second: combineNodesEvenly(ordered[1:], SplitHorizontal),
		}
		l.Focus = focus
		l.SyncStackToFocus()
		return canonical, true
	case PresetMainTop:
		if len(tiles) <= 1 {
			return canonical, false
		}
		ordered := moveFocusNodeFirst(tiles, focus)
		l.Root = &Node{
			Dir:    SplitHorizontal,
			Ratio:  mainPresetRatio,
			First:  ordered[0],
			Second: combineNodesEvenly(ordered[1:], SplitVertical),
		}
		l.Focus = focus
		l.SyncStackToFocus()
		return canonical, true
	case PresetTiled:
		if len(tiles) <= 1 {
			return canonical, false
		}
		l.Root = buildTiledGridNodes(tiles)
		l.Focus = focus
		l.SyncStackToFocus()
		return canonical, true
	default:
		return "", false
	}
}

// Equalize balances split ratios across the existing BSP topology without changing split axes.
func (l *TileLayout) Equalize() bool {
	_, changed := l.ApplyPreset(PresetEqualize)
	return changed
}

// RotateSplits flips every split axis in the tree (vertical <-> horizontal).
func (l *TileLayout) RotateSplits() bool {
	_, changed := l.ApplyPreset(PresetRotateSplits)
	return changed
}

// CyclePreset applies the next layout preset in CyclePresets after lastPreset.
func (l *TileLayout) CyclePreset(lastPreset string) (string, bool) {
	if l == nil || l.PaneCount() <= 1 {
		return "", false
	}
	curIdx := -1
	if norm, ok := NormalizePreset(lastPreset); ok {
		for i, p := range CyclePresets {
			if p == norm {
				curIdx = i
				break
			}
		}
	}
	next := CyclePresets[(curIdx+1)%len(CyclePresets)]
	return l.ApplyPreset(next)
}

func collectTileNodes(n *Node) []*Node {
	var out []*Node
	var walk func(*Node)
	walk = func(cur *Node) {
		if cur == nil {
			return
		}
		if cur.IsLeaf() {
			out = append(out, cur.Clone())
			return
		}
		walk(cur.First)
		walk(cur.Second)
	}
	walk(n)
	return out
}

func moveFocusNodeFirst(nodes []*Node, focus PaneID) []*Node {
	out := make([]*Node, 0, len(nodes))
	found := false
	for _, nd := range nodes {
		if nd.HasPane(focus) {
			out = append(out, nd)
			found = true
			break
		}
	}
	if !found {
		return append(out, nodes...)
	}
	for _, nd := range nodes {
		if !nd.HasPane(focus) {
			out = append(out, nd)
		}
	}
	return out
}

// buildTiledGridNodes constructs a balanced 2D grid preserving Stack leaves as atomic tiles.
func buildTiledGridNodes(nodes []*Node) *Node {
	n := len(nodes)
	if n == 0 {
		return nil
	}
	if n == 1 {
		return nodes[0]
	}
	if n == 2 {
		return combineNodesEvenly(nodes, SplitVertical)
	}
	rows := int(math.Floor(math.Sqrt(float64(n))))
	if rows < 2 {
		rows = 2
	}
	baseCols := n / rows
	extra := n % rows

	rowNodes := make([]*Node, 0, rows)
	pos := 0
	for r := 0; r < rows; r++ {
		count := baseCols
		if r < extra {
			count++
		}
		rowNodes = append(rowNodes, combineNodesEvenly(nodes[pos:pos+count], SplitVertical))
		pos += count
	}
	return combineNodesEvenly(rowNodes, SplitHorizontal)
}

func combineNodesEvenly(nodes []*Node, dir SplitDir) *Node {
	if len(nodes) == 0 {
		return nil
	}
	if len(nodes) == 1 {
		return nodes[0]
	}
	return &Node{
		Dir:    dir,
		Ratio:  clampRatio(1.0 / float64(len(nodes))),
		First:  nodes[0],
		Second: combineNodesEvenly(nodes[1:], dir),
	}
}

func equalizeTree(n *Node) {
	if n == nil || n.IsLeaf() {
		return
	}
	wFirst := axisWeight(n.First, n.Dir)
	wSecond := axisWeight(n.Second, n.Dir)
	if wFirst+wSecond > 0 {
		n.Ratio = clampRatio(float64(wFirst) / float64(wFirst+wSecond))
	} else {
		n.Ratio = 0.5
	}
	equalizeTree(n.First)
	equalizeTree(n.Second)
}

func axisWeight(n *Node, dir SplitDir) int {
	if n == nil || n.IsLeaf() || n.Dir != dir {
		return 1
	}
	return axisWeight(n.First, dir) + axisWeight(n.Second, dir)
}

func rotateTree(n *Node) {
	if n == nil || n.IsLeaf() {
		return
	}
	if n.Dir == SplitVertical {
		n.Dir = SplitHorizontal
	} else {
		n.Dir = SplitVertical
	}
	rotateTree(n.First)
	rotateTree(n.Second)
}
