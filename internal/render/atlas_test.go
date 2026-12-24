package render

import "testing"

// TestCellMetricsScaleWithFontSize guards the native-physical-resolution
// rendering approach: Font.Size is multiplied by the device scale factor
// before NewAtlas is called (see Client.rescale), so cellW/cellH at a 2x
// scale should come out ~double what they are at 1x. Rasterizing small
// and then scaling the resulting texture up (instead of rasterizing at
// the already-doubled size) is exactly the nearest-neighbor-blur bug
// this is meant to catch.
func TestCellMetricsScaleWithFontSize(t *testing.T) {
	a1, err := NewAtlas(13, 1.0)
	if err != nil {
		t.Fatalf("NewAtlas(1x): %v", err)
	}
	a2, err := NewAtlas(26, 1.0)
	if err != nil {
		t.Fatalf("NewAtlas(2x): %v", err)
	}
	w1, h1 := a1.CellSize()
	w2, h2 := a2.CellSize()

	// Both sizes are independently rounded to whole pixels (see
	// NewAtlas), so allow +/-1px of slack rather than requiring exact
	// doubling.
	if diff := w2 - 2*w1; diff < -1 || diff > 1 {
		t.Fatalf("cellW at 2x = %v, want ~%v (cellW at 1x = %v)", w2, 2*w1, w1)
	}
	if diff := h2 - 2*h1; diff < -1 || diff > 1 {
		t.Fatalf("cellH at 2x = %v, want ~%v (cellH at 1x = %v)", h2, 2*h1, h1)
	}
}
