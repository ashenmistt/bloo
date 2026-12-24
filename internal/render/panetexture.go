package render

import (
	"image"
	"image/color"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/vt"
)

// PaneTexture owns the offscreen *ebiten.Image for one pane's terminal
// grid, per spec: "Each pane renders its grid into its own offscreen
// texture ... Only panes whose content changed re-render their
// texture." Re-rendering is coarse (whole texture, not per-cell diff),
// which is a deliberate simplification for this prototype.
//
// The whole grid — background fills, glyphs, underline/strikethrough —
// is batched into vertex/index buffers (reused across frames, not
// reallocated) and drawn in one DrawTriangles call against the shared
// Atlas image, per the spec's own stated design ("batch quads, one
// DrawTriangles call per pane") and matching how real terminal
// renderers (Ghostty, Alacritty) avoid thousands of tiny per-cell draw
// calls a frame.
type PaneTexture struct {
	atlas      *Atlas
	img        *ebiten.Image
	cols, rows int
	padding    float64 // breathing room (px) between the pane border and the text grid
	// lineThickness is the underline/strikethrough stroke width, in the
	// same pixel space as the atlas (the caller rounds it from the
	// current device scale factor, so a hairline stays a crisp whole
	// pixel at any Retina scale instead of a fixed "1" that would look
	// proportionally thinner as physical resolution goes up).
	lineThickness float64
	// backgroundOpacity (0..1) scales the alpha of the base, whole-
	// texture background fill only — see Render, where it's applied as
	// an independent alphaScale on that one quad, not baked into bg
	// itself, so it can never leak into anything drawn on top of it
	// (glyphs, underline/strikethrough, and per-cell explicit
	// backgrounds all keep their own full alpha regardless of this).
	backgroundOpacity float64

	defaultFg, defaultBg color.Color

	// vertices/indices are reused across Render calls (truncated to
	// length 0, capacity kept) to avoid steady-state per-frame
	// allocations once warmed up.
	vertices []ebiten.Vertex
	indices  []uint16
}

func NewPaneTexture(atlas *Atlas, cols, rows int, defaultFg, defaultBg color.Color, padding, lineThickness, backgroundOpacity float64) *PaneTexture {
	if padding < 0 {
		padding = 0
	}
	if lineThickness < 1 {
		lineThickness = 1
	}
	if backgroundOpacity < 0 {
		backgroundOpacity = 0
	}
	if backgroundOpacity > 1 {
		backgroundOpacity = 1
	}
	cellW, cellH := atlas.CellSize()
	w := int(cellW*float64(cols) + 2*padding)
	h := int(cellH*float64(rows) + 2*padding)
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return &PaneTexture{
		atlas:             atlas,
		img:               ebiten.NewImage(w, h),
		cols:              cols,
		rows:              rows,
		padding:           padding,
		lineThickness:     lineThickness,
		backgroundOpacity: backgroundOpacity,
		defaultFg:         defaultFg,
		defaultBg:         defaultBg,
	}
}

func (pt *PaneTexture) Image() *ebiten.Image { return pt.img }

func (pt *PaneTexture) PixelSize() (w, h int) {
	b := pt.img.Bounds()
	return b.Dx(), b.Dy()
}

// Resize reallocates the backing texture if the cell grid size changed.
// Per spec, this should only be called once an animation settles, never
// every frame.
func (pt *PaneTexture) Resize(cols, rows int) {
	if cols == pt.cols && rows == pt.rows {
		return
	}
	cellW, cellH := pt.atlas.CellSize()
	w := int(cellW*float64(cols) + 2*pt.padding)
	h := int(cellH*float64(rows) + 2*pt.padding)
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	pt.img = ebiten.NewImage(w, h)
	pt.cols, pt.rows = cols, rows
}

// Render repaints the whole texture from the terminal's current grid.
// Callers should only call this when the pane's content actually
// changed, to honor "only panes whose content changed re-render".
func (pt *PaneTexture) Render(term vt.Terminal) {
	cellW, cellH := pt.atlas.CellSize()
	pt.img.Clear()

	bg := term.BackgroundColor()
	if bg == nil {
		bg = pt.defaultBg
	}
	defFg := term.ForegroundColor()
	if defFg == nil {
		defFg = pt.defaultFg
	}

	pt.vertices = pt.vertices[:0]
	pt.indices = pt.indices[:0]

	// Base layer: the whole texture (padding margin included) in the
	// pane's background color, so the breathing-room border around the
	// text is that color rather than leftover transparency. Scaled by
	// backgroundOpacity (not baked into bg) so it's the only thing this
	// opacity ever applies to — every quad appended after this one
	// (per-cell explicit backgrounds, glyphs, underline/strikethrough)
	// uses its own full alpha and draws over it normally.
	bounds := pt.img.Bounds()
	pt.appendQuadAlpha(0, 0, float32(bounds.Dx()), float32(bounds.Dy()), pt.atlas.WhiteRect, bg, float32(pt.backgroundOpacity))

	for y := 0; y < pt.rows; y++ {
		x := 0
		for x < pt.cols {
			cell := term.CellAt(x, y)
			pt.appendCell(cell, x, y, cellW, cellH, defFg, bg)
			if cell.Width > 1 {
				x += cell.Width
			} else {
				x++
			}
		}
	}

	pt.img.DrawTriangles(pt.vertices, pt.indices, pt.atlas.Image(), nil)
}

func (pt *PaneTexture) appendCell(cell vt.Cell, col, row int, cellW, cellH float64, defFg, defBg color.Color) {
	fg, bgc := cell.Fg, cell.Bg
	if fg == nil {
		fg = defFg
	}
	if bgc == nil {
		bgc = defBg
	}
	if cell.Attrs.Has(vt.AttrReverse) {
		fg, bgc = bgc, fg
	}

	px, py := float32(float64(col)*cellW+pt.padding), float32(float64(row)*cellH+pt.padding)
	w := float32(cellW * float64(max(cell.Width, 1)))
	ch := float32(cellH)

	// Only fill the bg if it differs from the texture's already-filled
	// default background, to avoid redundant (if cheap) quads.
	if !colorsEqual(bgc, defBg) {
		pt.appendQuad(px, py, w, ch, pt.atlas.WhiteRect, bgc)
	}

	if cell.Content != "" && cell.Content != " " && !cell.Attrs.Has(vt.AttrConceal) {
		rect := pt.atlas.GlyphRect(cell.Content, cell.Attrs.Has(vt.AttrBold), cell.Attrs.Has(vt.AttrItalic), cell.Width)
		glyphColor := fg
		alphaScale := float32(1)
		if cell.Attrs.Has(vt.AttrFaint) {
			alphaScale = 0.6
		}
		pt.appendQuadAlpha(px, py, w, ch, rect, glyphColor, alphaScale)
	}

	if cell.Attrs.Has(vt.AttrUnderline) {
		lt := float32(pt.lineThickness)
		pt.appendQuad(px, py+ch-lt, w, lt, pt.atlas.WhiteRect, fg)
	}
	if cell.Attrs.Has(vt.AttrStrikethrough) {
		pt.appendQuad(px, py+ch/2, w, float32(pt.lineThickness), pt.atlas.WhiteRect, fg)
	}
}

// appendQuad batches one solid/textured rect into the shared vertex
// buffer as two triangles, sampling src (either a glyph's rect or the
// atlas's reserved white patch) from the shared atlas image.
func (pt *PaneTexture) appendQuad(x, y, w, h float32, src image.Rectangle, clr color.Color) {
	pt.appendQuadAlpha(x, y, w, h, src, clr, 1)
}

func (pt *PaneTexture) appendQuadAlpha(x, y, w, h float32, src image.Rectangle, clr color.Color, alphaScale float32) {
	r, g, b, a := straightAlphaFloats(clr)
	a *= alphaScale

	sx0, sy0 := float32(src.Min.X), float32(src.Min.Y)
	sx1, sy1 := float32(src.Max.X), float32(src.Max.Y)

	base := uint16(len(pt.vertices))
	pt.vertices = append(pt.vertices,
		ebiten.Vertex{DstX: x, DstY: y, SrcX: sx0, SrcY: sy0, ColorR: r, ColorG: g, ColorB: b, ColorA: a},
		ebiten.Vertex{DstX: x + w, DstY: y, SrcX: sx1, SrcY: sy0, ColorR: r, ColorG: g, ColorB: b, ColorA: a},
		ebiten.Vertex{DstX: x, DstY: y + h, SrcX: sx0, SrcY: sy1, ColorR: r, ColorG: g, ColorB: b, ColorA: a},
		ebiten.Vertex{DstX: x + w, DstY: y + h, SrcX: sx1, SrcY: sy1, ColorR: r, ColorG: g, ColorB: b, ColorA: a},
	)
	pt.indices = append(pt.indices,
		base, base+1, base+2,
		base+1, base+3, base+2,
	)
}

// straightAlphaFloats converts a color.Color (whose RGBA() method
// always returns alpha-premultiplied components, per the standard
// image/color contract) into straight-alpha 0..1 floats, which is what
// ebiten.Vertex color fields expect by default (ColorScaleModeStraightAlpha).
func straightAlphaFloats(c color.Color) (r, g, b, a float32) {
	if c == nil {
		return 0, 0, 0, 0
	}
	pr, pg, pb, pa := c.RGBA()
	if pa == 0 {
		return 0, 0, 0, 0
	}
	a = float32(pa) / 0xffff
	r = float32(pr) / float32(pa)
	g = float32(pg) / float32(pa)
	b = float32(pb) / float32(pa)
	return
}

func colorsEqual(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == b
	}
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return ar == br && ag == bg && ab == bb && aa == ba
}

// CellOrigin returns the top-left pixel of cell (col,row) within the
// texture, used by the caller to place the (separately animated) cursor
// overlay and to compute click-to-cell mapping for selection.
func (pt *PaneTexture) CellOrigin(col, row int) (x, y float64) {
	cellW, cellH := pt.atlas.CellSize()
	return float64(col)*cellW + pt.padding, float64(row)*cellH + pt.padding
}

func (pt *PaneTexture) CellSize() (w, h float64) { return pt.atlas.CellSize() }

func (pt *PaneTexture) Padding() float64 { return pt.padding }
