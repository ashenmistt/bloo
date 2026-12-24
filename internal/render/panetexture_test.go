package render

import (
	"image"
	"image/color"
	"testing"

	"bloo/internal/vt"
)

// TestPaneTextureRendersWithoutPanicking is a smoke test: Ebitengine
// images normally require a running game loop/GPU context, but
// ebiten.NewImage and image manipulation work fine in a plain `go test`
// process (no window needed) as long as we never call RunGame. This
// catches atlas/font-loading and draw-call wiring bugs before they show
// up only when the real GUI is running.
func TestPaneTextureRendersWithoutPanicking(t *testing.T) {
	atlas, err := NewAtlas(13, 1.2)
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

	const padding = 11.0
	pt := NewPaneTexture(atlas, 20, 5, color.White, color.Black, padding, 1, 1)
	pt.Render(term)

	w, h := pt.PixelSize()
	wantW := int(cellW*20 + 2*padding)
	wantH := int(cellH*5 + 2*padding)
	if w != wantW || h != wantH {
		t.Fatalf("pixel size = %dx%d, want %dx%d", w, h, wantW, wantH)
	}
}

func TestPaneTextureResize(t *testing.T) {
	atlas, err := NewAtlas(13, 1.2)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	pt := NewPaneTexture(atlas, 10, 5, color.White, color.Black, 11, 1, 1)
	w1, h1 := pt.PixelSize()
	pt.Resize(20, 10)
	w2, h2 := pt.PixelSize()
	if w2 <= w1 || h2 <= h1 {
		t.Fatalf("expected texture to grow: %dx%d -> %dx%d", w1, h1, w2, h2)
	}
}

func TestGlyphRectCaching(t *testing.T) {
	atlas, err := NewAtlas(13, 1.2)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	r1 := atlas.GlyphRect("a", false, false, 1)
	r2 := atlas.GlyphRect("a", false, false, 1)
	if r1 != r2 {
		t.Fatal("expected identical glyph requests to return the same cached rect")
	}
	r3 := atlas.GlyphRect("a", true, false, 1)
	if r1 == r3 {
		t.Fatal("expected bold variant to occupy a different atlas rect")
	}
}

func TestWideGlyphRectIsWider(t *testing.T) {
	atlas, err := NewAtlas(13, 1.2)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	narrow := atlas.GlyphRect("a", false, false, 1)
	wide := atlas.GlyphRect("日", false, false, 2)
	if wide.Dx() <= narrow.Dx() {
		t.Fatalf("wide glyph rect width %d should exceed narrow rect width %d", wide.Dx(), narrow.Dx())
	}
}

func TestNerdFontGlyphDoesNotPanic(t *testing.T) {
	atlas, err := NewAtlas(13, 1.2)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	// U+E0B0 is the Powerline right-pointing separator triangle, a
	// common Starship prompt glyph that plain JetBrains Mono doesn't
	// cover; this exercises the Nerd Font MultiFace fallback.
	rect := atlas.GlyphRect("", false, false, 1)
	if rect.Empty() {
		t.Fatal("GlyphRect returned an empty rect for the Powerline glyph")
	}
}

func TestGlyphRectsDoNotOverlap(t *testing.T) {
	atlas, err := NewAtlas(13, 1.2)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	seen := []struct {
		ch   string
		rect image.Rectangle
	}{}
	for _, ch := range []string{"a", "b", "W", "@", "~", "日", ""} {
		r := atlas.GlyphRect(ch, false, false, runeCellWidth(ch))
		for _, s := range seen {
			if r.Overlaps(s.rect) {
				t.Fatalf("glyph %q's rect %v overlaps %q's rect %v", ch, r, s.ch, s.rect)
			}
		}
		seen = append(seen, struct {
			ch   string
			rect image.Rectangle
		}{ch, r})
	}
	if atlas.WhiteRect.Overlaps(seen[0].rect) {
		t.Fatal("white patch overlaps a glyph rect")
	}
}

func runeCellWidth(s string) int {
	if s == "日" {
		return 2
	}
	return 1
}
