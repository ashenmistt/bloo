package render

import (
	"image"
	"image/color"
	"testing"

	"bloo/internal/rendertest"
	"bloo/internal/vt"
)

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

// renderText renders s on an 8x3 grid, white on blue by default, and
// returns a reader for one cell's pixels.
func renderText(t *testing.T, s string) (*PaneTexture, func(col, row int) []color.RGBA) {
	t.Helper()
	atlas, err := NewAtlas(26, 1)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	term := vt.NewCharmTerminal(8, 3)
	t.Cleanup(func() { term.Close() })
	term.SetDefaultColors(color.RGBA{0, 0, 200, 255}, color.White)
	term.Write([]byte(s))
	pt := NewPaneTexture(atlas, 8, 3, color.White, color.Black, 10, 2, 1)
	pt.Render(term)
	px := rendertest.Pixels(pt.Image())
	return pt, func(col, row int) (out []color.RGBA) {
		x0, y0 := pt.CellOrigin(col, row)
		cw, ch := pt.CellSize()
		for y := range int(ch) {
			for x := range int(cw) {
				out = append(out, px.RGBAAt(int(x0)+x, int(y0)+y))
			}
		}
		return out
	}
}

func TestDefaultBackgroundIsTransparent(t *testing.T) {
	pt, cell := renderText(t, "M\x1b[44m \x1b[48;2;0;0;200m \x1b[0;7m \x1b[0;4m \x1b[0;2mM")
	for _, c := range cell(6, 0) {
		if c != (color.RGBA{}) {
			t.Fatalf("empty cell pixel = %v, want transparent", c)
		}
	}
	expect(t, "Background()", color.RGBAModel.Convert(pt.Background()).(color.RGBA), color.RGBA{0, 0, 200, 255}, 0)

	solid := 0
	for _, c := range cell(0, 0) {
		// White text: premultiplied means every channel equals alpha.
		if c.R != c.A || c.G != c.A || c.B != c.A {
			t.Fatalf("glyph pixel %v is not premultiplied white", c)
		}
		if c.A == 255 {
			solid++
		}
	}
	if solid < 50 {
		t.Fatalf("only %d fully opaque text pixels", solid)
	}

	for col, what := range map[int]string{1: "SGR background", 2: "SGR background equal to the default", 3: "reversed cell"} {
		for _, c := range cell(col, 0) {
			if c.A != 255 {
				t.Fatalf("%s pixel = %v, want opaque", what, c)
			}
		}
	}
	underline := cell(4, 0)
	expect(t, "underline", underline[len(underline)-1], color.RGBA{255, 255, 255, 255}, 0)

	faint := color.RGBA{}
	for _, c := range cell(5, 0) {
		if c.A > faint.A {
			faint = c
		}
	}
	expect(t, "faint text", faint, color.RGBA{153, 153, 233, 255}, 1)
}

// TestGlyphsAreCopiedUnscaled compares a drawn cell with its atlas tile.
func TestGlyphsAreCopiedUnscaled(t *testing.T) {
	pt, cell := renderText(t, "M")
	tile := pt.atlas.GlyphRect("M", false, false, 1)
	atlas := rendertest.Pixels(pt.atlas.Image())
	cw, _ := pt.CellSize()
	for i, c := range cell(0, 0) {
		x, y := i%int(cw), i/int(cw)
		if want := atlas.RGBAAt(tile.Min.X+x, tile.Min.Y+y); c != want {
			t.Fatalf("texel %d,%d = %v, atlas has %v", x, y, c, want)
		}
	}
}
