package layout

import (
	"math"
	"testing"
)

func approxEq(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestSingleLeafFillsBounds(t *testing.T) {
	root := NewLeaf(1)
	bounds := Rect{X: 0, Y: 0, W: 1000, H: 800}
	rects := ComputeRects(root, bounds, 12)
	r := rects[1]
	if !approxEq(r.X, 12) || !approxEq(r.Y, 12) || !approxEq(r.W, 976) || !approxEq(r.H, 776) {
		t.Fatalf("single leaf rect = %+v", r)
	}
}

func TestSplitWideBecomesVertical(t *testing.T) {
	root := NewLeaf(1)
	wideRect := Rect{X: 0, Y: 0, W: 1000, H: 400} // wider than tall
	root, err := Split(root, 1, 2, wideRect)
	if err != nil {
		t.Fatal(err)
	}
	if root.Orientation != Vertical {
		t.Fatalf("orientation = %v, want Vertical for a wide pane", root.Orientation)
	}
	if root.First.PaneID != 1 || root.Second.PaneID != 2 {
		t.Fatalf("children = %d, %d", root.First.PaneID, root.Second.PaneID)
	}
}

func TestSplitTallBecomesHorizontal(t *testing.T) {
	root := NewLeaf(1)
	tallRect := Rect{X: 0, Y: 0, W: 400, H: 1000} // taller than wide
	root, err := Split(root, 1, 2, tallRect)
	if err != nil {
		t.Fatal(err)
	}
	if root.Orientation != Horizontal {
		t.Fatalf("orientation = %v, want Horizontal for a tall pane", root.Orientation)
	}
}

func TestComputeRectsTwoPaneVerticalSplit(t *testing.T) {
	root := &Node{
		Orientation: Vertical,
		Ratio:       0.5,
		First:       NewLeaf(1),
		Second:      NewLeaf(2),
	}
	bounds := Rect{X: 0, Y: 0, W: 1012, H: 800} // chosen so inner W (after 12px edge gaps) = 988
	rects := ComputeRects(root, bounds, 12)
	r1, r2 := rects[1], rects[2]

	// Both panes should span the full inner height.
	if !approxEq(r1.H, 776) || !approxEq(r2.H, 776) {
		t.Fatalf("heights: %v, %v", r1.H, r2.H)
	}
	// There should be exactly one gap between them.
	if !approxEq(r2.X-(r1.X+r1.W), 12) {
		t.Fatalf("gap between panes = %v, want 12", r2.X-(r1.X+r1.W))
	}
	// Combined width plus edge gaps plus inter-pane gap should equal bounds.W.
	total := r1.W + r2.W + 12 /*inter-pane*/ + 2*12 /*edges*/
	if !approxEq(total, bounds.W) {
		t.Fatalf("total width = %v, want %v", total, bounds.W)
	}
}

func TestAsymmetricRatio(t *testing.T) {
	root := &Node{
		Orientation: Vertical,
		Ratio:       0.75,
		First:       NewLeaf(1),
		Second:      NewLeaf(2),
	}
	bounds := Rect{X: 0, Y: 0, W: 1000, H: 500}
	rects := ComputeRects(root, bounds, 0) // zero gap simplifies the math
	if !approxEq(rects[1].W, 750) || !approxEq(rects[2].W, 250) {
		t.Fatalf("rects = %+v", rects)
	}
}

func TestCloseMergesSiblingUp(t *testing.T) {
	// ((1 | 2) | 3): close 2, expect (1 | 3).
	root := &Node{
		Orientation: Vertical,
		Ratio:       0.5,
		First: &Node{
			Orientation: Vertical,
			Ratio:       0.5,
			First:       NewLeaf(1),
			Second:      NewLeaf(2),
		},
		Second: NewLeaf(3),
	}
	newRoot, err := Close(root, 2)
	if err != nil {
		t.Fatal(err)
	}
	ids := leafIDs(newRoot)
	if len(ids) != 2 || !ids[1] || !ids[3] {
		t.Fatalf("after close, leaves = %v", ids)
	}
}

func TestCloseLastPaneYieldsNilTree(t *testing.T) {
	root := NewLeaf(1)
	newRoot, err := Close(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if newRoot != nil {
		t.Fatalf("expected nil tree, got %+v", newRoot)
	}
}

func TestCloseUnknownPaneErrors(t *testing.T) {
	root := NewLeaf(1)
	if _, err := Close(root, 99); err == nil {
		t.Fatal("expected error for unknown pane")
	}
}

func TestSwapExchangesPositionsNotIdentity(t *testing.T) {
	root := &Node{
		Orientation: Vertical,
		Ratio:       0.5,
		First:       NewLeaf(1),
		Second:      NewLeaf(2),
	}
	bounds := Rect{X: 0, Y: 0, W: 1000, H: 500}
	before := ComputeRects(root, bounds, 0)

	newRoot, err := Swap(root, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	after := ComputeRects(newRoot, bounds, 0)

	// Pane 1 should now occupy where pane 2 used to be, and vice versa.
	if before[1] != after[2] || before[2] != after[1] {
		t.Fatalf("swap did not exchange rects: before=%+v after=%+v", before, after)
	}
}

func TestAdjustRatioClampsAndTargetsCorrectAxis(t *testing.T) {
	root := &Node{
		Orientation: Vertical,
		Ratio:       0.5,
		First:       NewLeaf(1),
		Second:      NewLeaf(2),
	}
	// Growing pane 1 to the right should increase the vertical split's ratio.
	grown, err := AdjustRatio(root, 1, Right, 0.05)
	if err != nil {
		t.Fatal(err)
	}
	if !approxEq(grown.Ratio, 0.55) {
		t.Fatalf("ratio after grow = %v, want 0.55", grown.Ratio)
	}

	// Up/Down should have no effect: no Horizontal ancestor exists.
	unchanged, err := AdjustRatio(root, 1, Up, 0.05)
	if err != nil {
		t.Fatal(err)
	}
	if !approxEq(unchanged.Ratio, 0.5) {
		t.Fatalf("ratio should be unchanged, got %v", unchanged.Ratio)
	}

	// Clamp at MaxRatio.
	clamped := root
	for range 20 {
		clamped, _ = AdjustRatio(clamped, 1, Right, 0.05)
	}
	if clamped.Ratio > MaxRatio {
		t.Fatalf("ratio %v exceeds MaxRatio %v", clamped.Ratio, MaxRatio)
	}
}

func TestFindNeighborDirectional(t *testing.T) {
	// Layout:
	// +-------+-------+
	// |   1   |   2   |
	// +-------+-------+
	// |       3       |
	// +---------------+
	root := &Node{
		Orientation: Horizontal,
		Ratio:       0.5,
		First: &Node{
			Orientation: Vertical,
			Ratio:       0.5,
			First:       NewLeaf(1),
			Second:      NewLeaf(2),
		},
		Second: NewLeaf(3),
	}
	bounds := Rect{X: 0, Y: 0, W: 1000, H: 1000}
	rects := ComputeRects(root, bounds, 0)

	if n, ok := FindNeighbor(rects, 1, Right); !ok || n != 2 {
		t.Fatalf("right of 1 = %d, %v; want 2", n, ok)
	}
	if n, ok := FindNeighbor(rects, 2, Left); !ok || n != 1 {
		t.Fatalf("left of 2 = %d, %v; want 1", n, ok)
	}
	if n, ok := FindNeighbor(rects, 1, Down); !ok || n != 3 {
		t.Fatalf("down of 1 = %d, %v; want 3", n, ok)
	}
	if n, ok := FindNeighbor(rects, 3, Up); !ok {
		t.Fatalf("up of 3 should find something, got ok=%v n=%d", ok, n)
	}
	if _, ok := FindNeighbor(rects, 1, Up); ok {
		t.Fatal("up of 1 should find nothing")
	}
}

func TestRectsAreWholePixels(t *testing.T) {
	var root *Node = NewLeaf(1)
	bounds := Rect{W: 2561, H: 1597}
	for id := uint32(2); id <= 7; id++ {
		root, _ = Split(root, id-1, id, ComputeRects(root, bounds, 12)[id-1])
	}
	for id, r := range ComputeRects(root, bounds, 12) {
		for _, v := range []float64{r.X, r.Y, r.W, r.H} {
			if v != math.Trunc(v) {
				t.Errorf("pane %d rect %+v is not on whole pixels", id, r)
			}
		}
	}
	rects := ComputeRects(root, bounds, 12)
	if gap := rects[2].X - (rects[1].X + rects[1].W); gap != 12 {
		t.Errorf("gap = %v, want 12", gap)
	}
}

func TestSibling(t *testing.T) {
	// (1 | (2 / 3))
	inner := &Node{Orientation: Horizontal, Ratio: 0.5, First: NewLeaf(2), Second: NewLeaf(3)}
	root := &Node{Orientation: Vertical, Ratio: 0.5, First: NewLeaf(1), Second: inner}
	if got := Sibling(root, 3); got == nil || got.PaneID != 2 {
		t.Errorf("sibling of 3 = %+v, want leaf 2", got)
	}
	if got := Leaves(Sibling(root, 1)); len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Errorf("sibling leaves of 1 = %v, want [2 3]", got)
	}
	if Sibling(NewLeaf(1), 1) != nil {
		t.Error("a lone pane has no sibling")
	}
}

func leafIDs(n *Node) map[uint32]bool {
	out := map[uint32]bool{}
	var walk func(*Node)
	walk = func(n *Node) {
		if n == nil {
			return
		}
		if n.Leaf {
			out[n.PaneID] = true
			return
		}
		walk(n.First)
		walk(n.Second)
	}
	walk(n)
	return out
}
