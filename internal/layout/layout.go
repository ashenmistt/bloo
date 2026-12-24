// Package layout implements Bloo's binary space partition: a pure
// function from a tree + window size to a target rect per pane. It knows
// nothing about rendering, animation or the GUI — only geometry.
package layout

import (
	"fmt"
	"math"
)

type Orientation int

const (
	// Vertical splits place children side by side (left/right), divided
	// by a vertical line. Horizontal splits stack children top/bottom,
	// divided by a horizontal line.
	Vertical Orientation = iota
	Horizontal
)

type Direction int

const (
	Left Direction = iota
	Down
	Up
	Right
)

const (
	MinRatio     = 0.1
	MaxRatio     = 0.9
	DefaultRatio = 0.5
)

// Node is a binary space partition tree. A Node is either a leaf (holds a
// pane id) or a split (holds an orientation, ratio and two children).
// Trees are treated as immutable: every mutating operation below returns
// a new tree, sharing unmodified subtrees with the original.
type Node struct {
	Leaf        bool
	PaneID      uint32
	Orientation Orientation
	Ratio       float64
	First       *Node
	Second      *Node
}

func NewLeaf(paneID uint32) *Node {
	return &Node{Leaf: true, PaneID: paneID}
}

func clampRatio(r float64) float64 {
	if r < MinRatio {
		return MinRatio
	}
	if r > MaxRatio {
		return MaxRatio
	}
	return r
}

type Rect struct {
	X, Y, W, H float64
}

// chooseOrientation implements "a new pane splits the focused pane along
// its longer side": the longer dimension is divided, so each resulting
// child is closer to square (the same rule Hyprland's dwindle layout
// uses).
func chooseOrientation(r Rect) Orientation {
	if r.W > r.H {
		return Vertical
	}
	return Horizontal
}

// path records, for each ancestor split on the way down to a target leaf,
// the split node itself and which child branch (true = First) was taken.
type pathEntry struct {
	node      *Node
	tookFirst bool
}

func findPath(root *Node, paneID uint32) ([]pathEntry, *Node) {
	if root == nil {
		return nil, nil
	}
	if root.Leaf {
		if root.PaneID == paneID {
			return nil, root
		}
		return nil, nil
	}
	if path, leaf := findPath(root.First, paneID); leaf != nil {
		return append([]pathEntry{{root, true}}, path...), leaf
	}
	if path, leaf := findPath(root.Second, paneID); leaf != nil {
		return append([]pathEntry{{root, false}}, path...), leaf
	}
	return nil, nil
}

// rebuild reconstructs the tree given a (possibly modified) path of
// ancestors and a new subtree to install at the end of that path. This is
// how mutations stay pure: copy only the spine, reuse everything else.
func rebuild(path []pathEntry, newSubtree *Node) *Node {
	result := newSubtree
	for i := len(path) - 1; i >= 0; i-- {
		e := path[i]
		cp := *e.node
		if e.tookFirst {
			cp.First = result
		} else {
			cp.Second = result
		}
		result = &cp
	}
	return result
}

// Split splits the leaf identified by targetPaneID into a new split node
// whose two children are the original pane and newPaneID. targetRect is
// that leaf's current on-screen rect, used only to decide the split
// orientation (longer side is divided). The new pane becomes Second
// (i.e. appears after the original in the tree).
func Split(root *Node, targetPaneID, newPaneID uint32, targetRect Rect) (*Node, error) {
	path, leaf := findPath(root, targetPaneID)
	if leaf == nil {
		return nil, fmt.Errorf("layout: pane %d not found", targetPaneID)
	}
	newSplit := &Node{
		Leaf:        false,
		Orientation: chooseOrientation(targetRect),
		Ratio:       DefaultRatio,
		First:       NewLeaf(leaf.PaneID),
		Second:      NewLeaf(newPaneID),
	}
	return rebuild(path, newSplit), nil
}

// Close removes the leaf identified by paneID, replacing its parent split
// with the sibling subtree. Closing the last remaining pane returns a nil
// tree (an empty workspace).
func Close(root *Node, paneID uint32) (*Node, error) {
	path, leaf := findPath(root, paneID)
	if leaf == nil {
		return nil, fmt.Errorf("layout: pane %d not found", paneID)
	}
	if len(path) == 0 {
		// paneID was the whole tree.
		return nil, nil
	}
	return rebuild(path[:len(path)-1], path[len(path)-1].sibling()), nil
}

func (e pathEntry) sibling() *Node {
	if e.tookFirst {
		return e.node.Second
	}
	return e.node.First
}

// Sibling returns the subtree that shares paneID's parent split, which is
// what takes over its space when it closes. It is nil if paneID is alone
// or not in the tree.
func Sibling(root *Node, paneID uint32) *Node {
	path, _ := findPath(root, paneID)
	if len(path) == 0 {
		return nil
	}
	return path[len(path)-1].sibling()
}

// Leaves lists the pane ids in tree order.
func Leaves(n *Node) []uint32 {
	if n == nil {
		return nil
	}
	if n.Leaf {
		return []uint32{n.PaneID}
	}
	return append(Leaves(n.First), Leaves(n.Second)...)
}

// Swap exchanges the positions (not the ids) of two leaves in the tree.
func Swap(root *Node, paneA, paneB uint32) (*Node, error) {
	var found [2]bool
	newRoot := swapLeaves(root, paneA, paneB, &found)
	if !found[0] {
		return nil, fmt.Errorf("layout: pane %d not found", paneA)
	}
	if !found[1] {
		return nil, fmt.Errorf("layout: pane %d not found", paneB)
	}
	return newRoot, nil
}

func swapLeaves(node *Node, a, b uint32, found *[2]bool) *Node {
	if node == nil {
		return nil
	}
	if node.Leaf {
		switch node.PaneID {
		case a:
			found[0] = true
			return NewLeaf(b)
		case b:
			found[1] = true
			return NewLeaf(a)
		default:
			return node
		}
	}
	cp := *node
	cp.First = swapLeaves(node.First, a, b, found)
	cp.Second = swapLeaves(node.Second, a, b, found)
	return &cp
}

// AdjustRatio grows or shrinks the nearest ancestor split whose
// orientation matches dir, by delta (positive grows toward dir). The
// result is clamped to [MinRatio, MaxRatio]. If no ancestor split has a
// matching orientation, the tree is returned unchanged.
func AdjustRatio(root *Node, paneID uint32, dir Direction, delta float64) (*Node, error) {
	path, leaf := findPath(root, paneID)
	if leaf == nil {
		return nil, fmt.Errorf("layout: pane %d not found", paneID)
	}
	var axisOrientation Orientation
	var sign float64
	switch dir {
	case Left:
		axisOrientation, sign = Vertical, -1
	case Right:
		axisOrientation, sign = Vertical, 1
	case Up:
		axisOrientation, sign = Horizontal, -1
	case Down:
		axisOrientation, sign = Horizontal, 1
	}
	for i := len(path) - 1; i >= 0; i-- {
		if path[i].node.Orientation != axisOrientation {
			continue
		}
		replacement := *path[i].node // same children, only Ratio changes
		replacement.Ratio = clampRatio(replacement.Ratio + sign*delta)
		return rebuild(path[:i], &replacement), nil
	}
	return root, nil
}

// ComputeRects walks the tree and returns the target rect for every pane,
// given the overall window bounds and the gap (in pixels) to leave
// between panes and from the window edge. Rects sit on whole pixels: edges
// are rounded, not sizes, so neighbours keep an exact gap between them.
func ComputeRects(root *Node, bounds Rect, gap float64) map[uint32]Rect {
	out := make(map[uint32]Rect)
	if root == nil {
		return out
	}
	gap = math.Round(gap)
	inner := Rect{
		X: bounds.X + gap,
		Y: bounds.Y + gap,
		W: bounds.W - 2*gap,
		H: bounds.H - 2*gap,
	}
	computeRectsInto(root, inner, gap, out)
	return out
}

func computeRectsInto(node *Node, r Rect, gap float64, out map[uint32]Rect) {
	if node.Leaf {
		x, y := math.Round(r.X), math.Round(r.Y)
		out[node.PaneID] = Rect{X: x, Y: y, W: math.Round(r.X+r.W) - x, H: math.Round(r.Y+r.H) - y}
		return
	}
	switch node.Orientation {
	case Vertical:
		firstW := r.W*node.Ratio - gap/2
		secondW := r.W*(1-node.Ratio) - gap/2
		if firstW < 0 {
			firstW = 0
		}
		if secondW < 0 {
			secondW = 0
		}
		computeRectsInto(node.First, Rect{X: r.X, Y: r.Y, W: firstW, H: r.H}, gap, out)
		computeRectsInto(node.Second, Rect{X: r.X + firstW + gap, Y: r.Y, W: secondW, H: r.H}, gap, out)
	case Horizontal:
		firstH := r.H*node.Ratio - gap/2
		secondH := r.H*(1-node.Ratio) - gap/2
		if firstH < 0 {
			firstH = 0
		}
		if secondH < 0 {
			secondH = 0
		}
		computeRectsInto(node.First, Rect{X: r.X, Y: r.Y, W: r.W, H: firstH}, gap, out)
		computeRectsInto(node.Second, Rect{X: r.X, Y: r.Y + firstH + gap, W: r.W, H: secondH}, gap, out)
	}
}

// FindNeighbor finds the leaf geometrically closest to paneID's rect in
// direction dir, using the already-computed rects map. It returns false
// if there is no pane in that direction.
func FindNeighbor(rects map[uint32]Rect, paneID uint32, dir Direction) (uint32, bool) {
	cur, ok := rects[paneID]
	if !ok {
		return 0, false
	}
	const eps = 0.5
	curCX, curCY := cur.X+cur.W/2, cur.Y+cur.H/2

	var best uint32
	bestDist := -1.0
	found := false
	for id, r := range rects {
		if id == paneID {
			continue
		}
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		// inDir uses edges, not centers: a pane that merely straddles
		// the right column (e.g. a full-width pane below) must not
		// count as "to the right" just because its center is further
		// right on the x axis.
		var inDir bool
		var dist float64
		switch dir {
		case Left:
			inDir = r.X+r.W <= cur.X+eps
			dist = (curCX - cx) + verticalPenalty(curCY, cy)
		case Right:
			inDir = r.X >= cur.X+cur.W-eps
			dist = (cx - curCX) + verticalPenalty(curCY, cy)
		case Up:
			inDir = r.Y+r.H <= cur.Y+eps
			dist = (curCY - cy) + verticalPenalty(curCX, cx)
		case Down:
			inDir = r.Y >= cur.Y+cur.H-eps
			dist = (cy - curCY) + verticalPenalty(curCX, cx)
		}
		if !inDir {
			continue
		}
		if !found || dist < bestDist {
			best, bestDist, found = id, dist, true
		}
	}
	return best, found
}

// verticalPenalty discourages picking a neighbor that is far off-axis,
// so moving focus "right" prefers a pane roughly at the same height over
// one merely further right but much higher or lower.
func verticalPenalty(a, b float64) float64 {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d * 0.25
}
