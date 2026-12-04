package render

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/hajimehoshi/ebiten/v2"
	text "github.com/hajimehoshi/ebiten/v2/text/v2"
)

// fontSet is the four style variants a monospace terminal font needs.
type fontSet struct {
	regular, bold, italic, boldItalic *text.GoTextFaceSource
}

// findFontSet looks for "JetBrains Mono" under the usual macOS font
// directories (per spec: "Default font is JetBrains Mono if installed,
// else Menlo"). If found, it loads the regular/bold/italic/bold-italic
// TTFs directly so glyphs don't need faux styling. Otherwise it falls
// back to Menlo.ttc, a single collection file, and fakes bold/italic by
// transforming the regular glyph at draw time.
func findFontSet() (*fontSet, bool /* hasRealBoldItalic */, error) {
	home, _ := os.UserHomeDir()
	dirs := []string{
		filepath.Join(home, "Library", "Fonts"),
		"/Library/Fonts",
		"/System/Library/Fonts",
	}
	names := map[string]string{
		"regular":    "JetBrainsMono-Regular.ttf",
		"bold":       "JetBrainsMono-Bold.ttf",
		"italic":     "JetBrainsMono-Italic.ttf",
		"boldItalic": "JetBrainsMono-BoldItalic.ttf",
	}
	paths := map[string]string{}
	for _, dir := range dirs {
		for key, name := range names {
			if _, ok := paths[key]; ok {
				continue
			}
			p := filepath.Join(dir, name)
			if _, err := os.Stat(p); err == nil {
				paths[key] = p
			}
		}
	}
	if len(paths) == 4 {
		fs := &fontSet{}
		var err error
		if fs.regular, err = loadFaceSource(paths["regular"]); err != nil {
			return nil, false, err
		}
		if fs.bold, err = loadFaceSource(paths["bold"]); err != nil {
			return nil, false, err
		}
		if fs.italic, err = loadFaceSource(paths["italic"]); err != nil {
			return nil, false, err
		}
		if fs.boldItalic, err = loadFaceSource(paths["boldItalic"]); err != nil {
			return nil, false, err
		}
		return fs, true, nil
	}

	// Fall back to Menlo, a single TTC on every macOS install.
	const menlo = "/System/Library/Fonts/Menlo.ttc"
	sources, err := loadFaceCollection(menlo)
	if err != nil {
		return nil, false, fmt.Errorf("render: no JetBrains Mono and Menlo fallback failed: %w", err)
	}
	if len(sources) == 0 {
		return nil, false, fmt.Errorf("render: Menlo.ttc contained no faces")
	}
	return &fontSet{regular: sources[0]}, false, nil
}

func loadFaceSource(path string) (*text.GoTextFaceSource, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return text.NewGoTextFaceSource(f)
}

func loadFaceCollection(path string) ([]*text.GoTextFaceSource, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return text.NewGoTextFaceSourcesFromCollection(f)
}

// glyphKey identifies one cached rasterized glyph tile.
type glyphKey struct {
	content string
	bold    bool
	italic  bool
}

// Atlas rasterizes each (glyph, style) combination once into a small
// alpha-mask *ebiten.Image tile, cached and reused across every cell and
// every frame that uses it. Cells tint the cached tile with their own
// foreground color at draw time via ColorScale, rather than baking
// color into the cache.
type Atlas struct {
	fonts          *fontSet
	fauxBoldItalic bool // true if we had to fake bold/italic (Menlo fallback)
	size           float64
	cellW, cellH   float64

	tiles map[glyphKey]*ebiten.Image
}

func NewAtlas(size float64) (*Atlas, error) {
	fonts, hasReal, err := findFontSet()
	if err != nil {
		return nil, err
	}
	face := &text.GoTextFace{Source: fonts.regular, Size: size}
	m := face.Metrics()

	cellW := text.AdvanceAt("M", 1, face)
	if cellW <= 0 {
		cellW = size * 0.6
	}
	cellH := m.HAscent + m.HDescent + m.HLineGap
	if cellH <= 0 {
		cellH = size * 1.3
	}

	return &Atlas{
		fonts:          fonts,
		fauxBoldItalic: !hasReal,
		size:           size,
		cellW:          cellW,
		cellH:          cellH,
		tiles:          make(map[glyphKey]*ebiten.Image),
	}, nil
}

func (a *Atlas) CellSize() (w, h float64) { return a.cellW, a.cellH }

// GlyphTile returns the cached white-alpha tile for content (one
// grapheme cluster) in the given style, rasterizing it on first use.
// width is in cells (1 or 2, for wide CJK/emoji glyphs).
func (a *Atlas) GlyphTile(content string, bold, italic bool, width int) *ebiten.Image {
	key := glyphKey{content: content, bold: bold, italic: italic}
	if tile, ok := a.tiles[key]; ok {
		return tile
	}

	face := a.faceFor(bold, italic)
	w := int(a.cellW)*max(width, 1) + 1
	h := int(a.cellH) + 1
	tile := ebiten.NewImage(w, h)

	// text.Draw already top-aligns the rendering region at (0,0) by
	// default (LayoutOptions' zero value is AlignStart/AlignStart) —
	// it internally accounts for the face's ascent. Adding another
	// +ascent translate on top of that (as this code used to) pushes
	// every glyph down by a full ascent, off the bottom of this tiny
	// tile, leaving only a sliver of each character visible.
	opts := &text.DrawOptions{}
	if a.fauxBoldItalic && italic {
		// Fake italic: shear the glyph. (Real italic faces are used
		// whenever JetBrains Mono is installed, see findFontSet.)
		opts.GeoM.Skew(-0.2, 0)
		opts.GeoM.Translate(a.cellH*0.2, 0)
	}
	opts.ColorScale.Scale(1, 1, 1, 1)
	text.Draw(tile, content, face, opts)
	if a.fauxBoldItalic && bold {
		// Fake bold: draw a second pass offset by half a pixel.
		opts2 := &text.DrawOptions{}
		opts2.GeoM.Translate(0.6, 0)
		opts2.ColorScale.Scale(1, 1, 1, 1)
		text.Draw(tile, content, face, opts2)
	}

	a.tiles[key] = tile
	return tile
}

func (a *Atlas) faceFor(bold, italic bool) *text.GoTextFace {
	if a.fauxBoldItalic {
		return &text.GoTextFace{Source: a.fonts.regular, Size: a.size}
	}
	switch {
	case bold && italic:
		return &text.GoTextFace{Source: a.fonts.boldItalic, Size: a.size}
	case bold:
		return &text.GoTextFace{Source: a.fonts.bold, Size: a.size}
	case italic:
		return &text.GoTextFace{Source: a.fonts.italic, Size: a.size}
	default:
		return &text.GoTextFace{Source: a.fonts.regular, Size: a.size}
	}
}
