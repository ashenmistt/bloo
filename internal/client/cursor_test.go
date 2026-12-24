package client

import (
	"testing"

	"bloo/internal/config"
	"bloo/internal/render"
)

// TestCursorTargetMatchesTextOrigin guards against the cursor overlay
// drifting out of alignment with the glyph underneath it: appendCell in
// panetexture.go insets every cell by the pane's padding, so the cursor
// must land on the exact same pixel — which is why SyncCursorTarget goes
// through PaneTexture.CellOrigin instead of reimplementing col*cellW
// itself (that inline version used to miss the padding term entirely).
func TestCursorTargetMatchesTextOrigin(t *testing.T) {
	atlas, err := render.NewAtlas(13, 1.0)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	cfg := config.Default()

	p := NewPane(1, 1, "/", 20, 5, atlas, 0, 0, 200, 100, cfg, 1, nil)
	defer p.Term.Close()

	p.Term.Write([]byte("hello\r\nworld"))
	p.SyncCursorTarget()

	if p.lastCursorCol == 0 && p.lastCursorRow == 0 {
		t.Fatal("cursor is still at cell (0,0); test didn't actually exercise cursor movement")
	}

	wantX, wantY := p.Texture.CellOrigin(p.lastCursorCol, p.lastCursorRow)
	if p.CursorX.Target() != wantX || p.CursorY.Target() != wantY {
		t.Fatalf("cursor target (%v, %v) != text cell origin (%v, %v) for cell (%d, %d)",
			p.CursorX.Target(), p.CursorY.Target(), wantX, wantY, p.lastCursorCol, p.lastCursorRow)
	}
}
