package render

import "testing"

// TestCompositeShaderCompiles catches Kage compile errors (e.g. a
// wrong Fragment signature type) via `go test`, rather than only when
// the real GUI happens to draw a pane.
func TestCompositeShaderCompiles(t *testing.T) {
	if _, err := NewCompositeShader(); err != nil {
		t.Fatalf("NewCompositeShader: %v", err)
	}
}
