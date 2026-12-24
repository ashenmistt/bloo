package render

import (
	"image"
	"image/color"
	"math"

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

	defaultFg, defaultBg color.Color
	// background is the terminal's default background as of the last
	// Render (programs can change it with OSC 11).
	background color.Color

	// vertices/indices are reused across Render calls (truncated to
	// length 0, capacity kept) to avoid steady-state per-frame
	// allocations once warmed up.
	vertices []ebiten.Vertex
	indices  []uint32
}

// NewPaneTexture's last parameter is unused: background opacity is the
// compositor's job, see PaneDraw.BackgroundOpacity.
func NewPaneTexture(atlas *Atlas, cols, rows int, defaultFg, defaultBg color.Color, padding, lineThickness, _ float64) *PaneTexture {
	// Whole pixels, or every glyph would be resampled off-grid.
	padding = max(math.Round(padding), 0)
	if lineThickness < 1 {
		lineThickness = 1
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
		atlas:         atlas,
		img:           ebiten.NewImage(w, h),
		cols:          cols,
		rows:          rows,
		padding:       padding,
		lineThickness: lineThickness,
		defaultFg:     defaultFg,
		defaultBg:     defaultBg,
		background:    defaultBg,
	}
}

// Image is transparent wherever a cell has the default background.
func (pt *PaneTexture) Image() *ebiten.Image { return pt.img }

// Background is the default background colour to composite Image over.
func (pt *PaneTexture) Background() color.Color { return pt.background }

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
	pt.img.Deallocate()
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
	pt.background = bg
	defFg := term.ForegroundColor()
	if defFg == nil {
		defFg = pt.defaultFg
	}

	pt.vertices = pt.vertices[:0]
	pt.indices = pt.indices[:0]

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

	pt.img.DrawTriangles32(pt.vertices, pt.indices, pt.atlas.Image(), nil)
}

func (pt *PaneTexture) appendCell(cell vt.Cell, col, row int, cellW, cellH float64, defFg, defBg color.Color) {
	fg, bgc := cell.Fg, cell.Bg
	if fg == nil {
		fg = defFg
	}
	explicitBg := bgc != nil
	if bgc == nil {
		bgc = defBg
	}
	if cell.Attrs.Has(vt.AttrReverse) {
		fg, bgc = bgc, fg
		explicitBg = true
	}

	px, py := float32(float64(col)*cellW+pt.padding), float32(float64(row)*cellH+pt.padding)
	w := float32(cellW * float64(max(cell.Width, 1)))
	ch := float32(cellH)

	// Explicit even when it equals the default colour: only cells with
	// no background of their own are see-through.
	if explicitBg {
		pt.appendQuad(px, py, w, ch, pt.atlas.WhiteRect, bgc)
	}

	if cell.Content != "" && cell.Content != " " && !cell.Attrs.Has(vt.AttrConceal) {
		rect := pt.atlas.GlyphRect(cell.Content, cell.Attrs.Has(vt.AttrBold), cell.Attrs.Has(vt.AttrItalic), cell.Width)
		// The tile has a one pixel gutter; sampling it too would squeeze
		// the glyph and drop a column.
		rect.Max = rect.Min.Add(image.Pt(int(w), int(ch)))
		glyphColor := fg
		if cell.Attrs.Has(vt.AttrFaint) {
			// Mixed, not translucent, so faint text stays opaque on glass.
			glyphColor = mixColors(bgc, fg, 0.6)
		}
		pt.appendQuad(px, py, w, ch, rect, glyphColor)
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
	r, g, b, a := straightAlphaFloats(clr)

	sx0, sy0 := float32(src.Min.X), float32(src.Min.Y)
	sx1, sy1 := float32(src.Max.X), float32(src.Max.Y)

	base := uint32(len(pt.vertices))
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

// mixColors blends from a (t=0) to b (t=1).
func mixColors(a, b color.Color, t float64) color.Color {
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	mix := func(x, y uint32) uint16 { return uint16(math.Round(float64(x) + (float64(y)-float64(x))*t)) }
	return color.RGBA64{R: mix(ar, br), G: mix(ag, bg), B: mix(ab, bb), A: mix(aa, ba)}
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
