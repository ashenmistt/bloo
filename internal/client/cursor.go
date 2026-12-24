package client

import (
	"image"
	"image/color"
	"math"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"

	"bloo/internal/render"
	"bloo/internal/vt"
)

// paneScaleCenter returns the center point and current Scale factor a
// pane's body is drawn around (see render.DrawPane), so the cursor and
// its trail can be scaled in lockstep with the pane around that same
// point instead of computing their own transform.
func paneScaleCenter(p *Pane, xOffset float64) (cx, cy, scale float64) {
	cx = p.X.Value() + xOffset + p.W.Value()/2
	cy = p.Y.Value() + p.H.Value()/2
	return cx, cy, p.Scale.Value()
}

func newPaneTransform(p *Pane, xOffset float64) paneTransform {
	cx, cy, scale := paneScaleCenter(p, xOffset)
	scale = max(scale, 1e-3)
	x, y := render.CenterScalePoint(cx, cy, scale, p.X.Value()+xOffset, p.Y.Value())
	return paneTransform{origin: point{x, y}, scale: scale}
}

// workspaceOffset is how far the running workspace slide displaces ws.
// It must agree with drawTransition.
func (c *Client) workspaceOffset(ws int) float64 {
	t := c.transition
	if t == nil {
		return 0
	}
	switch ws {
	case t.from:
		return t.progress.Value() * c.winW * t.direction
	case t.to:
		return -(1 - t.progress.Value()) * c.winW * t.direction
	}
	return 0
}

// cursorShape returns the cursor's cell, style and rectangle in pane-local
// pixels. A cursor on either half of a wide glyph covers all of it.
func (c *Client) cursorShape(p *Pane) (cell vt.Cell, style vt.CursorStyle, r rectangle) {
	pos := p.Term.CursorPosition()
	pos.X = max(min(pos.X, p.Cols-1), 0)
	if pos.X > 0 && p.Term.CellAt(pos.X-1, pos.Y).Width > 1 {
		pos.X--
	}
	cell = p.Term.CellAt(pos.X, pos.Y)
	style, _ = p.Term.CursorStyle()

	cw, ch := p.Texture.CellSize()
	x, y := p.Texture.CellOrigin(pos.X, pos.Y)
	r = rectangle{x, y, x + cw*float64(max(cell.Width, 1)), y + ch}
	stroke := max(math.Round(2*c.scale), 1)
	switch style {
	case vt.CursorUnderline:
		r.y0 = r.y1 - stroke
	case vt.CursorBar:
		r.x1 = r.x0 + stroke
	}
	return cell, style, r
}

// updateCursorTrail advances the trail towards the focused pane's cursor
// and reports whether it needs another frame. It must run once per frame,
// after animations, output and resizes have been applied.
func (c *Client) updateCursorTrail(dt time.Duration) bool {
	p := c.focusedPane()
	cur := c.cfg.Cursor
	if p == nil || cur.TrailMs <= 0 || !c.cfg.Animation.Enabled {
		c.trail = cursorTrail{}
		return false
	}
	_, _, r := c.cursorShape(p)
	cw, ch := p.Texture.CellSize()
	return c.trail.update(dt.Seconds(), trailConfig{
		rest:      float64(cur.TrailMs) / 1000,
		fast:      max(cur.TrailDecayFast, 1e-3),
		slow:      max(cur.TrailDecaySlow, 1e-3),
		threshold: float64(cur.TrailThreshold),
	}, trailInput{
		pane:   p.ID,
		at:     newPaneTransform(p, c.workspaceOffset(p.Workspace)),
		cursor: r,
		hidden: p.Term.CursorHidden(),
		cols:   p.Cols, rows: p.Rows,
		cellW: cw, cellH: ch,
	})
}

func (c *Client) drawCursorTrail(screen *ebiten.Image, p *Pane, xOffset float64) {
	draw := render.TrailDraw{Color: parseHexColor(c.cfg.Border.FocusedColor), Opacity: c.trail.opacity}
	if !c.trail.running || c.trail.last.pane != p.ID {
		if !c.trailWarm {
			// An invisible draw builds the GPU pipeline now, not in the
			// first frame of the first trail.
			c.trailWarm = true
			draw.Opacity = 0
			draw.Corners = [4][2]float64{{0, 0}, {4, 0}, {4, 4}, {0, 4}}
			render.DrawTrail(screen, draw)
		}
		return
	}
	at := newPaneTransform(p, xOffset)
	for i, corner := range c.trail.corners {
		s := at.screen(corner)
		draw.Corners[i] = [2]float64{s.x, s.y}
	}
	if p.Term.CursorHidden() {
		// A visible cursor is drawn over the trail; without one the trail
		// must not cover the text in its cell.
		_, _, r := c.cursorShape(p)
		a, b := at.screen(point{r.x0, r.y0}), at.screen(point{r.x1, r.y1})
		draw.Mask = [4]float64{a.x, a.y, b.x, b.y}
	}
	render.DrawTrail(screen, draw)
}

func (c *Client) drawCursor(screen *ebiten.Image, p *Pane, xOffset float64) {
	opacity := p.Opacity.Value()
	if p.Term.CursorHidden() || opacity <= 0 {
		return
	}
	opacity = min(opacity, 1)
	cell, style, r := c.cursorShape(p)
	at := newPaneTransform(p, xOffset)
	a, b := at.screen(point{r.x0, r.y0}), at.screen(point{r.x1, r.y1})
	if xOffset == 0 && p.Scale.Done() && p.RectSettled() {
		a, b = point{math.Round(a.x), math.Round(a.y)}, point{math.Round(b.x), math.Round(b.y)}
	}

	// While a pane is resizing its cursor can lie outside the visible part.
	pa, pb := at.screen(point{}), at.screen(point{p.W.Value(), p.H.Value()})
	clip := image.Rect(int(math.Floor(pa.x)), int(math.Floor(pa.y)), int(math.Ceil(pb.x)), int(math.Ceil(pb.y)))
	dst := screen.SubImage(clip.Intersect(screen.Bounds())).(*ebiten.Image)

	cr, cg, cb, _ := parseHexColor(c.cfg.Border.FocusedColor).RGBA()
	fill := premultiplied(cr, cg, cb, opacity)
	vector.FillRect(dst, float32(a.x), float32(a.y), float32(b.x-a.x), float32(b.y-a.y), fill, false)
	if style == vt.CursorBlock {
		bg := p.Term.BackgroundColor()
		if bg == nil {
			bg = parseHexColor(c.cfg.Colors.Background)
		}
		p.Texture.DrawCursorGlyph(dst, cell, a.x, a.y, at.scale, bg, opacity)
	}
}

func premultiplied(r, g, b uint32, alpha float64) color.RGBA64 {
	return color.RGBA64{
		R: uint16(float64(r) * alpha), G: uint16(float64(g) * alpha), B: uint16(float64(b) * alpha),
		A: uint16(0xffff * alpha),
	}
}
