package render

import (
	"image/color"
	"testing"

	"glide-go/internal/vt"
)

// TestPaneTextureRendersWithoutPanicking is a smoke test: Ebitengine
// images normally require a running game loop/GPU context, but
// ebiten.NewImage and image manipulation work fine in a plain `go test`
// process (no window needed) as long as we never call RunGame. This
// catches atlas/font-loading and draw-call wiring bugs before they show
// up only when the real GUI is running.
func TestPaneTextureRendersWithoutPanicking(t *testing.T) {
	atlas, err := NewAtlas(13)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	cellW, cellH := atlas.CellSize()
	if cellW <= 0 || cellH <= 0 {
		t.Fatalf("cell size = %vx%v, want positive", cellW, cellH)
	}

	term := vt.NewCharmTerminal(20, 5)
	defer term.Close()
	term.Write([]byte("hello \x1b[1;31mworld\x1b[0m"))

	pt := NewPaneTexture(atlas, 20, 5, color.White, color.Black)
	pt.Render(term)

	w, h := pt.PixelSize()
	wantW := int(cellW * 20)
	wantH := int(cellH * 5)
	if w != wantW || h != wantH {
		t.Fatalf("pixel size = %dx%d, want %dx%d", w, h, wantW, wantH)
	}
}

func TestPaneTextureResize(t *testing.T) {
	atlas, err := NewAtlas(13)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	pt := NewPaneTexture(atlas, 10, 5, color.White, color.Black)
	w1, h1 := pt.PixelSize()
	pt.Resize(20, 10)
	w2, h2 := pt.PixelSize()
	if w2 <= w1 || h2 <= h1 {
		t.Fatalf("expected texture to grow: %dx%d -> %dx%d", w1, h1, w2, h2)
	}
}

func TestGlyphTileCaching(t *testing.T) {
	atlas, err := NewAtlas(13)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	t1 := atlas.GlyphTile("a", false, false, 1)
	t2 := atlas.GlyphTile("a", false, false, 1)
	if t1 != t2 {
		t.Fatal("expected identical glyph requests to return the cached tile")
	}
	t3 := atlas.GlyphTile("a", true, false, 1)
	if t1 == t3 {
		t.Fatal("expected bold variant to be a different cached tile")
	}
}

func TestWideGlyphTileIsWider(t *testing.T) {
	atlas, err := NewAtlas(13)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	narrow := atlas.GlyphTile("a", false, false, 1)
	wide := atlas.GlyphTile("日", false, false, 2)
	nb := narrow.Bounds()
	wb := wide.Bounds()
	if wb.Dx() <= nb.Dx() {
		t.Fatalf("wide tile width %d should exceed narrow tile width %d", wb.Dx(), nb.Dx())
	}
}
