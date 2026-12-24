package render

import (
	"image"
	"image/color"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/vt"
)

// DrawCursorGlyph redraws a cell's glyph in clr at (x, y), over a block
// cursor that has just covered it.
func (pt *PaneTexture) DrawCursorGlyph(dst *ebiten.Image, cell vt.Cell, x, y, scale float64, clr color.Color, opacity float64) {
	if cell.Content == "" || cell.Content == " " || cell.Attrs.Has(vt.AttrConceal) {
		return
	}
	cellW, cellH := pt.atlas.CellSize()
	src := pt.atlas.GlyphRect(cell.Content, cell.Attrs.Has(vt.AttrBold), cell.Attrs.Has(vt.AttrItalic), cell.Width)
	w, h := cellW*float64(max(cell.Width, 1)), cellH
	src.Max = src.Min.Add(image.Pt(int(w), int(h)))
	w, h = w*scale, h*scale

	// The same texel-to-pixel mapping as appendCell, so the glyph does not
	// shift when the cursor lands on it.
	r, g, b, a := straightAlphaFloats(clr)
	a *= float32(opacity)
	vertex := func(dx, dy float64, sx, sy int) ebiten.Vertex {
		return ebiten.Vertex{
			DstX: float32(x + dx), DstY: float32(y + dy), SrcX: float32(sx), SrcY: float32(sy),
			ColorR: r, ColorG: g, ColorB: b, ColorA: a,
		}
	}
	vertices := [4]ebiten.Vertex{
		vertex(0, 0, src.Min.X, src.Min.Y), vertex(w, 0, src.Max.X, src.Min.Y),
		vertex(0, h, src.Min.X, src.Max.Y), vertex(w, h, src.Max.X, src.Max.Y),
	}
	indices := [6]uint16{0, 1, 2, 1, 3, 2}
	opts := &ebiten.DrawTrianglesOptions{}
	if scale != 1 {
		opts.Filter = ebiten.FilterLinear
	}
	dst.DrawTriangles(vertices[:], indices[:], pt.atlas.Image(), opts)
}
