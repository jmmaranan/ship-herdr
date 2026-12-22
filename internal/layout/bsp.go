package layout

import (
	"math"
	"sync/atomic"
)

// PaneID uniquely identifies a pane across all workspaces and tabs.
type PaneID uint32

// DockPaneIDBase reserves high-bit PaneIDs for outer pinned dock PaneWidget leaves
// so they never collide with allocated or persisted tab PaneIDs.
const DockPaneIDBase PaneID = 0x80000000

var nextPaneID atomic.Uint32

// AllocPaneID allocates a new globally unique PaneID.
func AllocPaneID() PaneID {
	return PaneID(nextPaneID.Add(1))
}

// SyncPaneID ensures future allocated IDs stay strictly above maxSeen (used after restore).
// Reserved high-bit dock PaneIDs (>= DockPaneIDBase) are ignored.
func SyncPaneID(maxSeen PaneID) {
	if maxSeen >= DockPaneIDBase {
		return
	}
	for {
		cur := nextPaneID.Load()
		if uint32(maxSeen) <= cur {
			return
		}
		if nextPaneID.CompareAndSwap(cur, uint32(maxSeen)) {
			return
		}
	}
}

// Rect is a terminal cell rectangle.
type Rect struct {
	X, Y, W, H int
}

// Edges describes per-side cell insets (margin, border, or padding).
type Edges struct {
	Top, Right, Bottom, Left int
}

// EdgesAll returns uniform insets on all four sides.
func EdgesAll(n int) Edges {
	return Edges{Top: n, Right: n, Bottom: n, Left: n}
}

// EdgesVH returns symmetric vertical (top/bottom) and horizontal (left/right) insets.
func EdgesVH(v, h int) Edges {
	return Edges{Top: v, Right: h, Bottom: v, Left: h}
}

// Inset shrinks r by e, clamping resulting W and H to at least 0.
func (r Rect) Inset(e Edges) Rect {
	return Rect{
		X: r.X + e.Left,
		Y: r.Y + e.Top,
		W: max(0, r.W-e.Left-e.Right),
		H: max(0, r.H-e.Top-e.Bottom),
	}
}

func (r Rect) Empty() bool {
	return r.W <= 0 || r.H <= 0
}

func (r Rect) Contains(x, y int) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// SplitDir identifies the orientation of a split divider.
type SplitDir string

const (
	// SplitVertical places children side by side (left | right, vertical divider).
	SplitVertical SplitDir = "vertical"
	// SplitHorizontal places children stacked (top / bottom, horizontal divider).
	SplitHorizontal SplitDir = "horizontal"
)

// NavDir is a cardinal navigation / swap / resize direction.
type NavDir int

const (
	NavLeft NavDir = iota
	NavDown
	NavUp
	NavRight
)

// Node is a serializable node in the BSP split tree.
// A leaf node either holds a single Pane, or a Stack of >= 2 PaneIDs sharing one tile
// (with Active indexing the displayed member). A 1-element Stack normalizes back to a
// plain leaf Node{Pane: id} so non-stacked layouts remain byte-identical to SchemaVersion 1.
type Node struct {
	Pane   PaneID   `json:"pane,omitempty"`
	Stack  []PaneID `json:"stack,omitempty"`
	Active int      `json:"active,omitempty"`
	Dir    SplitDir `json:"dir,omitempty"`
	Ratio  float64  `json:"ratio,omitempty"`
	First  *Node    `json:"first,omitempty"`
	Second *Node    `json:"second,omitempty"`
}

func (n *Node) IsLeaf() bool {
	return n.First == nil && n.Second == nil
}

// IsStack reports whether n is a leaf node holding 2 or more stacked panes.
func (n *Node) IsStack() bool {
	return n != nil && n.IsLeaf() && len(n.Stack) > 1
}

// Normalize collapses any 1-element Stack back into a plain leaf, clears Pane on stacks,
// and clamps Active into [0, len(Stack)-1].
func (n *Node) Normalize() {
	if n == nil || !n.IsLeaf() {
		return
	}
	if len(n.Stack) == 1 {
		n.Pane = n.Stack[0]
		n.Stack = nil
		n.Active = 0
		return
	}
	if len(n.Stack) == 0 {
		n.Active = 0
		return
	}
	n.Pane = 0
	if n.Active < 0 {
		n.Active = 0
	}
	if n.Active >= len(n.Stack) {
		n.Active = len(n.Stack) - 1
	}
}

// NormalizeTree recursively normalizes every leaf/stack node in a BSP tree.
func NormalizeTree(n *Node) {
	if n == nil {
		return
	}
	if n.IsLeaf() {
		n.Normalize()
		return
	}
	NormalizeTree(n.First)
	NormalizeTree(n.Second)
}

// ActivePane returns the displayed PaneID of a leaf or stack node.
func (n *Node) ActivePane() PaneID {
	if n == nil {
		return 0
	}
	if len(n.Stack) == 1 {
		return n.Stack[0]
	}
	if len(n.Stack) > 1 {
		idx := n.Active
		if idx < 0 {
			idx = 0
		}
		if idx >= len(n.Stack) {
			idx = len(n.Stack) - 1
		}
		return n.Stack[idx]
	}
	return n.Pane
}

// HasPane reports whether id is stored in leaf/stack node n.
func (n *Node) HasPane(id PaneID) bool {
	if n == nil || !n.IsLeaf() {
		return false
	}
	if len(n.Stack) > 0 {
		for _, pid := range n.Stack {
			if pid == id {
				return true
			}
		}
		return false
	}
	return n.Pane == id
}

func (n *Node) Clone() *Node {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Stack) > 0 {
		cp.Stack = make([]PaneID, len(n.Stack))
		copy(cp.Stack, n.Stack)
	}
	cp.First = n.First.Clone()
	cp.Second = n.Second.Clone()
	return &cp
}

// PaneRect holds the computed screen geometry for a pane.
type PaneRect struct {
	ID          PaneID
	Rect        Rect // outer area including pane header/border
	Inner       Rect // VT content area
	IsFocused   bool
	StackPanes  []PaneID // non-empty (len > 1) when this tile hosts a Stack node
	StackActive int      // index into StackPanes of ID
}

// SplitBorder describes a divider line between two sibling subtrees (for rendering & mouse drag).
// Source is empty for active-tab BSP splits, or a dock identifier ("dock:sidebar", "dock:drawer",
// "dock:sidebar-split", "dock:drawer-split") for outer pinned dock boundaries.
type SplitBorder struct {
	Pos    int      // X for SplitVertical, Y for SplitHorizontal
	Dir    SplitDir // orientation of the split
	Ratio  float64
	Area   Rect   // total bounding area of this split node
	Path   []bool // path from root: false = First, true = Second
	Source string // "" = tab BSP split, or "dock:*"
}

// TileLayout is a BSP tiling layout with focus and previous-focus tracking.
type TileLayout struct {
	Root      *Node  `json:"root"`
	Focus     PaneID `json:"focus"`
	PrevFocus PaneID `json:"prev_focus,omitempty"`
}

const (
	minSplitRatio = 0.10
	maxSplitRatio = 0.90
)

func clampRatio(r float64) float64 {
	if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		return 0.5
	}
	if r < minSplitRatio {
		return minSplitRatio
	}
	if r > maxSplitRatio {
		return maxSplitRatio
	}
	return r
}

// NewTileLayout creates a single-pane layout and returns it along with the root PaneID.
func NewTileLayout() (*TileLayout, PaneID) {
	id := AllocPaneID()
	return &TileLayout{
		Root:  &Node{Pane: id},
		Focus: id,
	}, id
}

// NewTileLayoutWithPane creates a single-pane layout for an existing PaneID.
func NewTileLayoutWithPane(id PaneID) *TileLayout {
	SyncPaneID(id)
	return &TileLayout{
		Root:  &Node{Pane: id},
		Focus: id,
	}
}

func (l *TileLayout) PaneCount() int {
	return countPanes(l.Root)
}

func countPanes(n *Node) int {
	if n == nil {
		return 0
	}
	if n.IsLeaf() {
		if len(n.Stack) > 0 {
			return len(n.Stack)
		}
		return 1
	}
	return countPanes(n.First) + countPanes(n.Second)
}

func (l *TileLayout) PaneIDs() []PaneID {
	var out []PaneID
	collectIDs(l.Root, &out)
	return out
}

func collectIDs(n *Node, out *[]PaneID) {
	if n == nil {
		return
	}
	if n.IsLeaf() {
		if len(n.Stack) > 0 {
			*out = append(*out, n.Stack...)
		} else {
			*out = append(*out, n.Pane)
		}
		return
	}
	collectIDs(n.First, out)
	collectIDs(n.Second, out)
}

func (l *TileLayout) Contains(id PaneID) bool {
	return findNode(l.Root, id) != nil
}

func findNode(n *Node, id PaneID) *Node {
	if n == nil {
		return nil
	}
	if n.IsLeaf() {
		if n.HasPane(id) {
			return n
		}
		return nil
	}
	if found := findNode(n.First, id); found != nil {
		return found
	}
	return findNode(n.Second, id)
}

// HasStack reports whether any leaf in the tree is a multi-pane Stack node.
func (l *TileLayout) HasStack() bool {
	return l != nil && hasStackNode(l.Root)
}

func hasStackNode(n *Node) bool {
	if n == nil {
		return false
	}
	if n.IsLeaf() {
		return len(n.Stack) > 1
	}
	return hasStackNode(n.First) || hasStackNode(n.Second)
}

// SyncStackToFocus ensures that if l.Focus resides inside a Stack node,
// that stack's Active index points to l.Focus (without touching l.PrevFocus).
func (l *TileLayout) SyncStackToFocus() {
	if l == nil || l.Root == nil || l.Focus == 0 {
		return
	}
	n := findNode(l.Root, l.Focus)
	if n == nil || len(n.Stack) == 0 {
		return
	}
	for i, pid := range n.Stack {
		if pid == l.Focus {
			n.Active = i
			break
		}
	}
	n.Normalize()
}

// SetFocus updates the focused pane, preserving the previously focused pane.
// If id is inside a Stack node, it also selects id as that stack's Active tab.
func (l *TileLayout) SetFocus(id PaneID) bool {
	n := findNode(l.Root, id)
	if n == nil {
		return false
	}
	if len(n.Stack) > 0 {
		for i, pid := range n.Stack {
			if pid == id {
				n.Active = i
				break
			}
		}
		n.Normalize()
	}
	if id != l.Focus {
		l.PrevFocus = l.Focus
		l.Focus = id
	}
	return true
}

// SplitFocused splits the focused pane in dir and moves focus to the new pane.
func (l *TileLayout) SplitFocused(dir SplitDir, ratio float64) PaneID {
	newID := l.SplitPane(l.Focus, dir, ratio)
	if newID != 0 {
		l.SetFocus(newID)
	}
	return newID
}

// SplitPane splits target's tile in dir without changing focus. Returns 0 if target isn't present.
// If target is inside a Stack node, the entire stack stays intact as the First sibling.
func (l *TileLayout) SplitPane(target PaneID, dir SplitDir, ratio float64) PaneID {
	node := findNode(l.Root, target)
	if node == nil {
		return 0
	}
	first := node.Clone()
	first.First = nil
	first.Second = nil
	first.Dir = ""
	first.Ratio = 0
	first.Normalize()
	newID := AllocPaneID()
	*node = Node{
		Dir:    dir,
		Ratio:  clampRatio(ratio),
		First:  first,
		Second: &Node{Pane: newID},
	}
	return newID
}

// AddToStack allocates a new PaneID and appends it to target's tile as a stack tab.
// Returns 0 if target is not present.
func (l *TileLayout) AddToStack(target PaneID) PaneID {
	node := findNode(l.Root, target)
	if node == nil {
		return 0
	}
	newID := AllocPaneID()
	if len(node.Stack) == 0 {
		node.Stack = []PaneID{node.Pane, newID}
		node.Pane = 0
		node.Active = 0
	} else {
		node.Stack = append(node.Stack, newID)
	}
	node.Normalize()
	return newID
}

// StackWith moves an existing pane (incoming) into target's tile as a stack tab and focuses it.
// Returns false if either pane is missing, equal, or already in the same stack.
func (l *TileLayout) StackWith(target, incoming PaneID) bool {
	return l.StackWithFocus(target, incoming, true)
}

// StackWithFocus moves an existing pane (incoming) into target's tile as a stack tab.
// When focus is false and the previous focus is not incoming, l.Focus stays put and
// if the target stack holds l.Focus its Active tab remains on l.Focus.
func (l *TileLayout) StackWithFocus(target, incoming PaneID, focus bool) bool {
	if l == nil || l.Root == nil || target == 0 || incoming == 0 || target == incoming {
		return false
	}
	tn := findNode(l.Root, target)
	in := findNode(l.Root, incoming)
	if tn == nil || in == nil || tn == in {
		return false
	}
	prevFocus := l.Focus
	newRoot, removed := removePane(l.Root, incoming)
	if !removed || newRoot == nil {
		return false
	}
	l.Root = newRoot
	tn = findNode(l.Root, target)
	if tn == nil {
		return false
	}
	if len(tn.Stack) == 0 {
		tn.Stack = []PaneID{tn.Pane, incoming}
		tn.Pane = 0
		tn.Active = 1
	} else {
		tn.Stack = append(tn.Stack, incoming)
		tn.Active = len(tn.Stack) - 1
	}
	tn.Normalize()
	if focus || prevFocus == incoming {
		l.SetFocus(incoming)
	} else {
		l.SyncStackToFocus()
	}
	return true
}

// UnstackPane pulls id out of its Stack node into a sibling split in dir (default vertical) and focuses it.
// Returns false if id is not inside a multi-pane Stack node.
func (l *TileLayout) UnstackPane(id PaneID, dir SplitDir) bool {
	return l.UnstackPaneWithFocus(id, dir, true)
}

// UnstackPaneWithFocus pulls id out of its Stack node into a sibling split in dir (default vertical).
// When focus is false and the previous focus is not id, l.Focus stays put (syncing its stack Active tab).
func (l *TileLayout) UnstackPaneWithFocus(id PaneID, dir SplitDir, focus bool) bool {
	if l == nil || l.Root == nil {
		return false
	}
	if dir != SplitHorizontal {
		dir = SplitVertical
	}
	n := findNode(l.Root, id)
	if n == nil || len(n.Stack) <= 1 {
		return false
	}
	idx := -1
	for i, pid := range n.Stack {
		if pid == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	prevFocus := l.Focus
	rem := make([]PaneID, 0, len(n.Stack)-1)
	rem = append(rem, n.Stack[:idx]...)
	rem = append(rem, n.Stack[idx+1:]...)
	active := n.Active
	if active >= idx && active > 0 {
		active--
	}
	if active >= len(rem) {
		active = len(rem) - 1
	}
	first := &Node{Stack: rem, Active: active}
	first.Normalize()
	*n = Node{
		Dir:    dir,
		Ratio:  0.5,
		First:  first,
		Second: &Node{Pane: id},
	}
	if focus || prevFocus == id {
		l.SetFocus(id)
	} else {
		l.SyncStackToFocus()
	}
	return true
}

// CycleStack cycles the active member of the Stack node containing paneID by delta.
// Returns the newly active PaneID (or paneID unchanged if not stacked).
func (l *TileLayout) CycleStack(paneID PaneID, delta int) PaneID {
	n := findNode(l.Root, paneID)
	if n == nil || len(n.Stack) <= 1 {
		return paneID
	}
	n.Normalize()
	next := (n.Active + delta) % len(n.Stack)
	if next < 0 {
		next += len(n.Stack)
	}
	n.Active = next
	id := n.Stack[next]
	l.SetFocus(id)
	return id
}

// StackPeers returns the Stack slice and Active index for the tile containing id (nil if not stacked).
func (l *TileLayout) StackPeers(id PaneID) ([]PaneID, int) {
	n := findNode(l.Root, id)
	if n == nil || len(n.Stack) <= 1 {
		return nil, 0
	}
	n.Normalize()
	cp := make([]PaneID, len(n.Stack))
	copy(cp, n.Stack)
	return cp, n.Active
}

// CloseFocused removes the focused pane if more than one pane exists.
func (l *TileLayout) CloseFocused() bool {
	return l.ClosePane(l.Focus)
}

// ClosePane removes id from the tree. Returns false if id is missing or is the last pane.
func (l *TileLayout) ClosePane(id PaneID) bool {
	if l.PaneCount() <= 1 || !l.Contains(id) {
		return false
	}
	ids := l.PaneIDs()
	nextFocus := l.Focus
	if l.Focus == id {
		// If closing a member of a multi-pane Stack, stay in that tile on the surviving Active member.
		if sn := findNode(l.Root, id); sn != nil && len(sn.Stack) > 1 {
			idx := -1
			for i, pid := range sn.Stack {
				if pid == id {
					idx = i
					break
				}
			}
			if idx >= 0 {
				nextActive := sn.Active
				if nextActive >= idx && nextActive > 0 {
					nextActive--
				}
				remLen := len(sn.Stack) - 1
				if nextActive >= remLen {
					nextActive = remLen - 1
				}
				if nextActive < idx {
					nextFocus = sn.Stack[nextActive]
				} else {
					nextFocus = sn.Stack[nextActive+1]
				}
			}
		} else if l.PrevFocus != 0 && l.PrevFocus != id && l.Contains(l.PrevFocus) {
			nextFocus = l.PrevFocus
		} else {
			pos := -1
			for i, pid := range ids {
				if pid == id {
					pos = i
					break
				}
			}
			if pos+1 < len(ids) {
				nextFocus = ids[pos+1]
			} else if pos > 0 {
				nextFocus = ids[pos-1]
			}
		}
	}
	newRoot, removed := removePane(l.Root, id)
	if !removed || newRoot == nil {
		return false
	}
	l.Root = newRoot
	if l.Focus == id {
		l.Focus = nextFocus
		l.PrevFocus = 0
		l.SyncStackToFocus()
	} else if l.PrevFocus == id {
		l.PrevFocus = 0
	}
	return true
}

func removePane(n *Node, id PaneID) (*Node, bool) {
	if n == nil {
		return nil, false
	}
	if n.IsLeaf() {
		if len(n.Stack) > 1 {
			idx := -1
			for i, pid := range n.Stack {
				if pid == id {
					idx = i
					break
				}
			}
			if idx < 0 {
				return n, false
			}
			rem := make([]PaneID, 0, len(n.Stack)-1)
			rem = append(rem, n.Stack[:idx]...)
			rem = append(rem, n.Stack[idx+1:]...)
			n.Stack = rem
			if n.Active >= idx && n.Active > 0 {
				n.Active--
			}
			n.Normalize()
			return n, true
		}
		if n.ActivePane() == id {
			return nil, true
		}
		return n, false
	}
	if n.First.IsLeaf() && len(n.First.Stack) <= 1 && n.First.ActivePane() == id {
		return n.Second, true
	}
	if n.Second.IsLeaf() && len(n.Second.Stack) <= 1 && n.Second.ActivePane() == id {
		return n.First, true
	}
	if first, ok := removePane(n.First, id); ok {
		n.First = first
		return n, true
	}
	if second, ok := removePane(n.Second, id); ok {
		n.Second = second
		return n, true
	}
	return n, false
}

// CycleNext moves focus to the next pane in tree order (wrapping).
func (l *TileLayout) CycleNext() PaneID {
	ids := l.PaneIDs()
	if len(ids) <= 1 {
		return l.Focus
	}
	for i, id := range ids {
		if id == l.Focus {
			next := ids[(i+1)%len(ids)]
			l.SetFocus(next)
			return next
		}
	}
	return l.Focus
}

// CyclePrev moves focus to the previous pane in tree order (wrapping).
func (l *TileLayout) CyclePrev() PaneID {
	ids := l.PaneIDs()
	if len(ids) <= 1 {
		return l.Focus
	}
	for i, id := range ids {
		if id == l.Focus {
			prev := ids[(i-1+len(ids))%len(ids)]
			l.SetFocus(prev)
			return prev
		}
	}
	return l.Focus
}

// ComputePanes calculates geometry for every visible pane in area (1-cell divider gaps).
// When zoomed is true, only the focused pane is returned filling the whole area.
func (l *TileLayout) ComputePanes(area Rect, zoomed bool) []PaneRect {
	return l.ComputePanesWithGap(area, zoomed, 1, 1)
}

// ComputePanesWithGap calculates geometry for every visible pane in area using vGap columns
// between SplitVertical (left/right) panes and hGap rows between SplitHorizontal (top/bottom) panes.
func (l *TileLayout) ComputePanesWithGap(area Rect, zoomed bool, vGap, hGap int) []PaneRect {
	if l == nil || l.Root == nil || area.Empty() {
		return nil
	}
	if zoomed && l.Contains(l.Focus) {
		pr := PaneRect{
			ID:        l.Focus,
			Rect:      area,
			Inner:     area,
			IsFocused: true,
		}
		if peers, act := l.StackPeers(l.Focus); len(peers) > 1 {
			pr.StackPanes = peers
			pr.StackActive = act
		}
		return []PaneRect{pr}
	}
	var out []PaneRect
	collectPanes(l.Root, area, l.Focus, vGap, hGap, &out)
	return out
}

func splitRectWithGap(area Rect, dir SplitDir, ratio float64, vGap, hGap int) (first, second Rect, dividerPos int) {
	r := clampRatio(ratio)
	if dir == SplitVertical {
		if vGap <= 0 {
			if area.W <= 1 {
				return area, Rect{area.X + area.W, area.Y, 0, area.H}, area.X
			}
			w1 := int(math.Round(float64(area.W) * r))
			if w1 < 1 {
				w1 = 1
			}
			if w1 > area.W-1 {
				w1 = area.W - 1
			}
			return Rect{area.X, area.Y, w1, area.H},
				Rect{area.X + w1, area.Y, area.W - w1, area.H},
				area.X + w1 - 1
		}
		// Reserve 1 column for the vertical divider when space permits.
		if area.W <= 2 {
			half := area.W / 2
			return Rect{area.X, area.Y, half, area.H},
				Rect{area.X + half, area.Y, area.W - half, area.H},
				area.X + half
		}
		usable := area.W - 1
		w1 := int(math.Round(float64(usable) * r))
		if w1 < 1 {
			w1 = 1
		}
		if w1 > usable-1 {
			w1 = usable - 1
		}
		w2 := usable - w1
		divX := area.X + w1
		return Rect{area.X, area.Y, w1, area.H},
			Rect{divX + 1, area.Y, w2, area.H},
			divX
	}
	// SplitHorizontal: top / bottom.
	if hGap <= 0 {
		if area.H <= 1 {
			return area, Rect{area.X, area.Y + area.H, area.W, 0}, area.Y
		}
		h1 := int(math.Round(float64(area.H) * r))
		if h1 < 1 {
			h1 = 1
		}
		if h1 > area.H-1 {
			h1 = area.H - 1
		}
		return Rect{area.X, area.Y, area.W, h1},
			Rect{area.X, area.Y + h1, area.W, area.H - h1},
			area.Y + h1 - 1
	}
	if area.H <= 2 {
		half := area.H / 2
		return Rect{area.X, area.Y, area.W, half},
			Rect{area.X, area.Y + half, area.W, area.H - half},
			area.Y + half
	}
	usable := area.H - 1
	h1 := int(math.Round(float64(usable) * r))
	if h1 < 1 {
		h1 = 1
	}
	if h1 > usable-1 {
		h1 = usable - 1
	}
	h2 := usable - h1
	divY := area.Y + h1
	return Rect{area.X, area.Y, area.W, h1},
		Rect{area.X, divY + 1, area.W, h2},
		divY
}

func collectPanes(n *Node, area Rect, focus PaneID, vGap, hGap int, out *[]PaneRect) {
	if n == nil || area.Empty() {
		return
	}
	if n.IsLeaf() {
		n.Normalize()
		activeID := n.ActivePane()
		pr := PaneRect{
			ID:        activeID,
			Rect:      area,
			Inner:     area,
			IsFocused: n.HasPane(focus),
		}
		if len(n.Stack) > 1 {
			peers := make([]PaneID, len(n.Stack))
			copy(peers, n.Stack)
			pr.StackPanes = peers
			pr.StackActive = n.Active
		}
		*out = append(*out, pr)
		return
	}
	first, second, _ := splitRectWithGap(area, n.Dir, n.Ratio, vGap, hGap)
	collectPanes(n.First, first, focus, vGap, hGap, out)
	collectPanes(n.Second, second, focus, vGap, hGap, out)
}

// Splits returns every split divider line in area for drawing and mouse drag resize (1-cell gaps).
func (l *TileLayout) Splits(area Rect, zoomed bool) []SplitBorder {
	return l.SplitsWithGap(area, zoomed, 1, 1)
}

// SplitsWithGap returns split divider lines matching ComputePanesWithGap(area, zoomed, vGap, hGap).
func (l *TileLayout) SplitsWithGap(area Rect, zoomed bool, vGap, hGap int) []SplitBorder {
	if l == nil || l.Root == nil || zoomed || area.Empty() {
		return nil
	}
	var out []SplitBorder
	collectSplits(l.Root, area, vGap, hGap, nil, &out)
	return out
}

func collectSplits(n *Node, area Rect, vGap, hGap int, path []bool, out *[]SplitBorder) {
	if n == nil || n.IsLeaf() || area.Empty() {
		return
	}
	first, second, pos := splitRectWithGap(area, n.Dir, n.Ratio, vGap, hGap)
	p := make([]bool, len(path))
	copy(p, path)
	*out = append(*out, SplitBorder{
		Pos:   pos,
		Dir:   n.Dir,
		Ratio: clampRatio(n.Ratio),
		Area:  area,
		Path:  p,
	})
	collectSplits(n.First, first, vGap, hGap, append(p, false), out)
	collectSplits(n.Second, second, vGap, hGap, append(p, true), out)
}

// SetSplitRatio updates the ratio of the split node addressed by path (from Splits()).
func (l *TileLayout) SetSplitRatio(path []bool, ratio float64) bool {
	if l == nil || l.Root == nil {
		return false
	}
	cur := l.Root
	for _, goSecond := range path {
		if cur == nil || cur.IsLeaf() {
			return false
		}
		if goSecond {
			cur = cur.Second
		} else {
			cur = cur.First
		}
	}
	if cur == nil || cur.IsLeaf() {
		return false
	}
	cur.Ratio = clampRatio(ratio)
	return true
}

// FindNeighbor returns the nearest pane in direction dir from l.Focus within area.
func (l *TileLayout) FindNeighbor(area Rect, dir NavDir) (PaneID, bool) {
	panes := l.ComputePanes(area, false)
	return FindNeighborInRects(panes, l.Focus, dir)
}

// FindNeighborInRects returns the nearest pane ID in direction dir from focusID
// across any flat slice of visible PaneRects (active tab panes + outer pinned dock widgets).
func FindNeighborInRects(panes []PaneRect, focusID PaneID, dir NavDir) (PaneID, bool) {
	var cur *PaneRect
	for i := range panes {
		if panes[i].ID == focusID {
			cur = &panes[i]
			break
		}
	}
	if cur == nil {
		return 0, false
	}
	curCX := cur.Rect.X + cur.Rect.W/2
	curCY := cur.Rect.Y + cur.Rect.H/2

	bestID := PaneID(0)
	bestPrimary := math.MaxInt
	bestSecondary := math.MaxInt

	for _, p := range panes {
		if p.ID == cur.ID {
			continue
		}
		var primary, secondary int
		var ok bool
		switch dir {
		case NavLeft:
			if p.Rect.X+p.Rect.W <= cur.Rect.X+1 && rangesOverlap(p.Rect.Y, p.Rect.Y+p.Rect.H, cur.Rect.Y, cur.Rect.Y+cur.Rect.H) {
				primary = cur.Rect.X - (p.Rect.X + p.Rect.W)
				if primary < 0 {
					primary = 0
				}
				secondary = absInt((p.Rect.Y + p.Rect.H/2) - curCY)
				ok = true
			}
		case NavRight:
			if p.Rect.X >= cur.Rect.X+cur.Rect.W-1 && rangesOverlap(p.Rect.Y, p.Rect.Y+p.Rect.H, cur.Rect.Y, cur.Rect.Y+cur.Rect.H) {
				primary = p.Rect.X - (cur.Rect.X + cur.Rect.W)
				if primary < 0 {
					primary = 0
				}
				secondary = absInt((p.Rect.Y + p.Rect.H/2) - curCY)
				ok = true
			}
		case NavUp:
			if p.Rect.Y+p.Rect.H <= cur.Rect.Y+1 && rangesOverlap(p.Rect.X, p.Rect.X+p.Rect.W, cur.Rect.X, cur.Rect.X+cur.Rect.W) {
				primary = cur.Rect.Y - (p.Rect.Y + p.Rect.H)
				if primary < 0 {
					primary = 0
				}
				secondary = absInt((p.Rect.X + p.Rect.W/2) - curCX)
				ok = true
			}
		case NavDown:
			if p.Rect.Y >= cur.Rect.Y+cur.Rect.H-1 && rangesOverlap(p.Rect.X, p.Rect.X+p.Rect.W, cur.Rect.X, cur.Rect.X+cur.Rect.W) {
				primary = p.Rect.Y - (cur.Rect.Y + cur.Rect.H)
				if primary < 0 {
					primary = 0
				}
				secondary = absInt((p.Rect.X + p.Rect.W/2) - curCX)
				ok = true
			}
		}
		if ok && (primary < bestPrimary || (primary == bestPrimary && secondary < bestSecondary)) {
			bestPrimary = primary
			bestSecondary = secondary
			bestID = p.ID
		}
	}
	return bestID, bestID != 0
}

// FocusDirection moves focus to the nearest pane in dir.
func (l *TileLayout) FocusDirection(area Rect, dir NavDir) bool {
	target, ok := l.FindNeighbor(area, dir)
	if !ok {
		return false
	}
	return l.SetFocus(target)
}

// SwapDirection swaps the focused pane with its neighbor in dir.
func (l *TileLayout) SwapDirection(area Rect, dir NavDir) bool {
	target, ok := l.FindNeighbor(area, dir)
	if !ok {
		return false
	}
	return l.SwapPanes(l.Focus, target)
}

// SwapPanes exchanges the positions of pane a and pane b in the BSP tree (or inside a Stack).
func (l *TileLayout) SwapPanes(a, b PaneID) bool {
	if a == b {
		return false
	}
	na := findNode(l.Root, a)
	nb := findNode(l.Root, b)
	if na == nil || nb == nil {
		return false
	}
	slot := func(n *Node, id PaneID) *PaneID {
		if len(n.Stack) > 0 {
			for i := range n.Stack {
				if n.Stack[i] == id {
					return &n.Stack[i]
				}
			}
		}
		return &n.Pane
	}
	pa := slot(na, a)
	pb := slot(nb, b)
	*pa, *pb = *pb, *pa
	if na == nb && len(na.Stack) > 0 {
		for i, pid := range na.Stack {
			if pid == l.Focus {
				na.Active = i
				break
			}
		}
	}
	return true
}

// ResizeFocused adjusts the nearest ancestor split matching dir's axis by delta (e.g. 0.05).
func (l *TileLayout) ResizeFocused(dir NavDir, delta float64) bool {
	if delta <= 0 {
		delta = 0.05
	}
	wantAxis := SplitVertical
	growFirst := false
	switch dir {
	case NavLeft:
		wantAxis = SplitVertical
		growFirst = false
	case NavRight:
		wantAxis = SplitVertical
		growFirst = true
	case NavUp:
		wantAxis = SplitHorizontal
		growFirst = false
	case NavDown:
		wantAxis = SplitHorizontal
		growFirst = true
	}

	var split *Node
	findNearestSplit(l.Root, l.Focus, wantAxis, &split)
	if split == nil {
		return false
	}
	if growFirst {
		split.Ratio = clampRatio(split.Ratio + delta)
	} else {
		split.Ratio = clampRatio(split.Ratio - delta)
	}
	return true
}

func findNearestSplit(n *Node, target PaneID, axis SplitDir, best **Node) bool {
	if n == nil {
		return false
	}
	if n.IsLeaf() {
		return n.HasPane(target)
	}
	if findNearestSplit(n.First, target, axis, best) || findNearestSplit(n.Second, target, axis, best) {
		if *best == nil && n.Dir == axis {
			*best = n
		}
		return true
	}
	return false
}

func rangesOverlap(a0, a1, b0, b1 int) bool {
	return a0 < b1 && b0 < a1
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
