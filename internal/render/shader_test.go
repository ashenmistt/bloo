package render

import "testing"

// TestShadersCompile catches Kage compile errors (e.g. a wrong
// Fragment signature type, like the earlier srcPos vec2/vec4 mistake)
// via `go test`, rather than only when the real GUI happens to draw a
// pane.
func TestShadersCompile(t *testing.T) {
	if _, err := NewShaders(); err != nil {
		t.Fatalf("NewShaders: %v", err)
	}
}
