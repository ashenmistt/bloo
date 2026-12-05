package render

import (
	"fmt"
	"image"
	"image/color"
	"math"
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

// findNerdFontSet looks for Hack Nerd Font Mono, used purely as a glyph
// fallback (via MultiFace) for Powerline/devicon/etc. codepoints that
// JetBrains Mono doesn't cover — exactly what prompts like Starship
// need to render icons instead of tofu boxes. It's additive: the
// primary font (JetBrains Mono, or Menlo) is unaffected, this only
// fills gaps in its coverage.
func findNerdFontSet() *fontSet {
	home, _ := os.UserHomeDir()
	dirs := []string{
		filepath.Join(home, "Library", "Fonts"),
		"/Library/Fonts",
	}
	names := map[string]string{
		"regular":    "HackNerdFontMono-Regular.ttf",
		"bold":       "HackNerdFontMono-Bold.ttf",
		"italic":     "HackNerdFontMono-Italic.ttf",
		"boldItalic": "HackNerdFontMono-BoldItalic.ttf",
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
	if len(paths) != 4 {
		return nil
	}
	fs := &fontSet{}
	var err error
	if fs.regular, err = loadFaceSource(paths["regular"]); err != nil {
		return nil
	}
	if fs.bold, err = loadFaceSource(paths["bold"]); err != nil {
		return nil
	}
	if fs.italic, err = loadFaceSource(paths["italic"]); err != nil {
		return nil
	}
	if fs.boldItalic, err = loadFaceSource(paths["boldItalic"]); err != nil {
		return nil
	}
	return fs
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

// atlasSize is the shared packed-atlas texture's side length. At typical
// terminal font sizes a glyph tile is roughly 10x20px, so a 2048x2048
// atlas holds on the order of 20,000 (glyph, style) combinations —
// far more than any realistic session's distinct character set — without
// ever needing to grow or evict.
const atlasSize = 2048

// whitePatchSize is a small solid-white square reserved at the atlas
// origin, sampled by every solid-color quad (cell backgrounds, cursor,
// underline/strikethrough) so those can batch into the exact same
// DrawTriangles call as glyphs, against the exact same source image.
const whitePatchSize = 4

// Atlas is a single shared, packed glyph texture: every (glyph, style)
// combination is rasterized once into its own sub-rect of one big
// *ebiten.Image (via a simple shelf packer), rather than living in its
// own small image. This is what lets PaneTexture batch an entire pane's
// redraw — every cell's background and glyph — into one DrawTriangles
// call instead of thousands of individual DrawImage calls, matching
// both the spec's own stated design ("one DrawTriangles call per pane")
// and the batched-instance approach real terminal renderers (Ghostty,
// Alacritty) use for the same reason: thousands of tiny draw calls per
// frame is what makes naive terminal rendering slow.
type Atlas struct {
	fonts          *fontSet
	fauxBoldItalic bool // true if we had to fake bold/italic (Menlo fallback)
	size           float64
	cellW, cellH   float64
	// topInset centers the glyph vertically within a cell taller than
	// the font's natural line height (lineHeight > 1): half the extra
	// space goes above the glyph, half below.
	topInset float64

	// faces[bold][italic] is precomputed once: the primary font, or
	// (when a Nerd Font was found) a MultiFace trying the primary font
	// first and falling back to the Nerd Font for glyphs it lacks —
	// e.g. Starship's Powerline/devicon prompt segments.
	faces [2][2]text.Face

	image *ebiten.Image // the shared packed atlas
	rects map[glyphKey]image.Rectangle

	// shelf packer cursor: glyphs are packed left-to-right, wrapping to
	// a new shelf (row) when a row is full. Glyph tiles are all roughly
	// the same height (one cell), so this wastes very little space.
	packX, packY, packShelfH int

	// WhiteRect is the reserved solid-white sub-rect every non-glyph
	// quad samples.
	WhiteRect image.Rectangle
}

// NewAtlas creates a glyph atlas at the given font size. lineHeight
// multiplies the font's natural line height (ascent+descent+line gap);
// 1.0 is the font's own spacing, >1 adds breathing room between rows.
func NewAtlas(size, lineHeight float64) (*Atlas, error) {
	if lineHeight <= 0 {
		lineHeight = 1
	}
	fonts, hasReal, err := findFontSet()
	if err != nil {
		return nil, err
	}
	nerd := findNerdFontSet()

	face := &text.GoTextFace{Source: fonts.regular, Size: size}
	m := face.Metrics()

	cellW := text.AdvanceAt("M", 1, face)
	if cellW <= 0 {
		cellW = size * 0.6
	}
	naturalH := m.HAscent + m.HDescent + m.HLineGap
	if naturalH <= 0 {
		naturalH = size * 1.3
	}
	cellH := naturalH * lineHeight

	// Snap both to whole pixels. Cell positions are col*cellW/row*cellH,
	// so a fractional cellW/cellH accumulates fractional destination
	// pixel offsets as col/row grow; combined with DrawTriangles'
	// default nearest-neighbor sampling (no interpolation), that makes
	// glyphs land on inconsistent sub-pixel offsets from cell to cell —
	// visibly uneven/jagged text, rather than the clean pixel-grid
	// alignment real terminal renderers rely on for crisp glyphs.
	cellW = math.Round(cellW)
	cellH = math.Round(cellH)

	atlasImg := ebiten.NewImage(atlasSize, atlasSize)
	whiteRect := image.Rect(0, 0, whitePatchSize, whitePatchSize)
	atlasImg.SubImage(whiteRect).(*ebiten.Image).Fill(color.White)

	a := &Atlas{
		fonts:          fonts,
		fauxBoldItalic: !hasReal,
		size:           size,
		cellW:          cellW,
		cellH:          cellH,
		topInset:       math.Round((cellH - naturalH) / 2),
		image:          atlasImg,
		rects:          make(map[glyphKey]image.Rectangle),
		packX:          whitePatchSize, // start packing glyphs right after the white patch
		WhiteRect:      whiteRect,
	}

	primarySrc := func(bold, italic bool) *text.GoTextFaceSource {
		if a.fauxBoldItalic {
			return fonts.regular
		}
		switch {
		case bold && italic:
			return fonts.boldItalic
		case bold:
			return fonts.bold
		case italic:
			return fonts.italic
		default:
			return fonts.regular
		}
	}
	nerdSrc := func(bold, italic bool) *text.GoTextFaceSource {
		if nerd == nil {
			return nil
		}
		switch {
		case bold && italic:
			return nerd.boldItalic
		case bold:
			return nerd.bold
		case italic:
			return nerd.italic
		default:
			return nerd.regular
		}
	}
	for _, bold := range []bool{false, true} {
		for _, italic := range []bool{false, true} {
			pf := &text.GoTextFace{Source: primarySrc(bold, italic), Size: size}
			var face text.Face = pf
			if ns := nerdSrc(bold, italic); ns != nil {
				if mf, err := text.NewMultiFace(pf, &text.GoTextFace{Source: ns, Size: size}); err == nil {
					face = mf
				}
			}
			a.faces[boolIdx(bold)][boolIdx(italic)] = face
		}
	}

	return a, nil
}

func boolIdx(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (a *Atlas) CellSize() (w, h float64) { return a.cellW, a.cellH }

// Image is the single shared packed atlas texture every glyph (and the
// reserved white patch) lives in — the one source image every quad in
// a pane's batched DrawTriangles call samples from.
func (a *Atlas) Image() *ebiten.Image { return a.image }

// GlyphRect returns the atlas sub-rect for content (one grapheme
// cluster) in the given style, rasterizing it into the shared atlas on
// first use. width is in cells (1 or 2, for wide CJK/emoji glyphs).
func (a *Atlas) GlyphRect(content string, bold, italic bool, width int) image.Rectangle {
	key := glyphKey{content: content, bold: bold, italic: italic}
	if r, ok := a.rects[key]; ok {
		return r
	}

	w := int(a.cellW)*max(width, 1) + 1
	h := int(a.cellH) + 1
	rect := a.allocate(w, h)
	sub := a.image.SubImage(rect).(*ebiten.Image)

	face := a.faceFor(bold, italic)

	// text.Draw already top-aligns the rendering region at (0,0) by
	// default (LayoutOptions' zero value is AlignStart/AlignStart) —
	// it internally accounts for the face's ascent. Adding another
	// +ascent translate on top of that (as this code used to) pushes
	// every glyph down by a full ascent, off the bottom of this tiny
	// tile, leaving only a sliver of each character visible.
	// A SubImage keeps the original image's absolute coordinate space
	// (it's a clipped view, not a coordinate-remapped copy — the same
	// as Go's standard image.SubImage convention), so drawing into it
	// still uses atlas-absolute coordinates: rect.Min plus the usual
	// top-inset/skew offsets.
	ox, oy := float64(rect.Min.X), float64(rect.Min.Y)
	opts := &text.DrawOptions{}
	if a.fauxBoldItalic && italic {
		// Fake italic: shear the glyph. (Real italic faces are used
		// whenever JetBrains Mono is installed, see findFontSet.)
		opts.GeoM.Skew(-0.2, 0)
		opts.GeoM.Translate(ox+a.cellH*0.2, oy+a.topInset)
	} else {
		opts.GeoM.Translate(ox, oy+a.topInset)
	}
	opts.ColorScale.Scale(1, 1, 1, 1)
	text.Draw(sub, content, face, opts)
	if a.fauxBoldItalic && bold {
		// Fake bold: draw a second pass offset by half a pixel.
		opts2 := &text.DrawOptions{}
		opts2.GeoM.Translate(ox+0.6, oy+a.topInset)
		opts2.ColorScale.Scale(1, 1, 1, 1)
		text.Draw(sub, content, face, opts2)
	}

	a.rects[key] = rect
	return rect
}

// allocate reserves a w x h sub-rect via a simple shelf packer: glyphs
// are packed left-to-right, wrapping to a new shelf when a row fills.
func (a *Atlas) allocate(w, h int) image.Rectangle {
	if a.packX+w > atlasSize {
		a.packX = 0
		a.packY += a.packShelfH
		a.packShelfH = 0
	}
	r := image.Rect(a.packX, a.packY, a.packX+w, a.packY+h)
	a.packX += w
	if h > a.packShelfH {
		a.packShelfH = h
	}
	return r
}

func (a *Atlas) faceFor(bold, italic bool) text.Face {
	if a.fauxBoldItalic {
		// Menlo fallback has only one real weight; bold/italic are
		// faked at draw time in GlyphTile instead of face selection.
		return a.faces[0][0]
	}
	return a.faces[boolIdx(bold)][boolIdx(italic)]
}
