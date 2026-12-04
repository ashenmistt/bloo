package render

import (
	"image/color"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"

	"bloo/internal/vt"
)

// PaneTexture owns the offscreen *ebiten.Image for one pane's terminal
// grid, per spec: "Each pane renders its grid into its own offscreen
// texture ... Only panes whose content changed re-render their
// texture." Re-rendering is coarse (whole texture, not per-cell diff),
// which is a deliberate simplification for this prototype.
type PaneTexture struct {
	atlas      *Atlas
	img        *ebiten.Image
	cols, rows int
	padding    float64 // breathing room (px) between the pane border and the text grid

	defaultFg, defaultBg color.Color
	cursorBlinkOn        bool

	// cursorPos tracks where to draw the smoothed cursor; the actual
	// smoothing (gliding between cells over 60ms) lives in the caller's
	// animation layer, which feeds already-interpolated pixel
	// coordinates into DrawCursorOverlay.
}

func NewPaneTexture(atlas *Atlas, cols, rows int, defaultFg, defaultBg color.Color, padding float64) *PaneTexture {
	if padding < 0 {
		padding = 0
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
		atlas:     atlas,
		img:       ebiten.NewImage(w, h),
		cols:      cols,
		rows:      rows,
		padding:   padding,
		defaultFg: defaultFg,
		defaultBg: defaultBg,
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
	// Fill the whole texture, padding margin included, so the
	// breathing-room border around the text is the pane's background
	// color rather than leftover transparency.
	bounds := pt.img.Bounds()
	vector.FillRect(pt.img, 0, 0, float32(bounds.Dx()), float32(bounds.Dy()), bg, false)

	defFg := term.ForegroundColor()
	if defFg == nil {
		defFg = pt.defaultFg
	}

	for y := 0; y < pt.rows; y++ {
		x := 0
		for x < pt.cols {
			cell := term.CellAt(x, y)
			pt.drawCell(cell, x, y, cellW, cellH, defFg, bg)
			if cell.Width > 1 {
				x += cell.Width
			} else {
				x++
			}
		}
	}
}

func (pt *PaneTexture) drawCell(cell vt.Cell, col, row int, cellW, cellH float64, defFg, defBg color.Color) {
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

	px, py := float64(col)*cellW+pt.padding, float64(row)*cellH+pt.padding
	w := cellW * float64(max(cell.Width, 1))

	// Only fill the bg if it differs from the texture's already-filled
	// default background, to avoid redundant draws on every cell.
	if !colorsEqual(bgc, defBg) {
		vector.FillRect(pt.img, float32(px), float32(py), float32(w), float32(cellH), bgc, false)
	}

	if cell.Content == "" || cell.Content == " " || cell.Attrs.Has(vt.AttrConceal) {
		return
	}

	tile := pt.atlas.GlyphTile(cell.Content, cell.Attrs.Has(vt.AttrBold), cell.Attrs.Has(vt.AttrItalic), cell.Width)
	opts := &ebiten.DrawImageOptions{}
	opts.GeoM.Translate(px, py)
	var cs ebiten.ColorScale
	cs.ScaleWithColor(fg)
	if cell.Attrs.Has(vt.AttrFaint) {
		cs.ScaleAlpha(0.6)
	}
	opts.ColorScale = cs
	pt.img.DrawImage(tile, opts)

	if cell.Attrs.Has(vt.AttrUnderline) {
		vector.StrokeLine(pt.img, float32(px), float32(py+cellH-1), float32(px+w), float32(py+cellH-1), 1, fg, false)
	}
	if cell.Attrs.Has(vt.AttrStrikethrough) {
		vector.StrokeLine(pt.img, float32(px), float32(py+cellH/2), float32(px+w), float32(py+cellH/2), 1, fg, false)
	}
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
