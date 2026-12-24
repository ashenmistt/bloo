package client

import (
	"image/color"
	"math"
	"sort"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"

	"bloo/internal/config"
	"bloo/internal/render"
	"bloo/internal/vt"
)

// Draw composites every visible pane onto screen and returns how long
// re-rendering dirty pane textures took, for the HUD's "render time"
// line (not counting the final screen composite itself, which is cheap
// and GPU-side).
func (c *Client) Draw(screen *ebiten.Image) (renderTime time.Duration) {
	screen.Fill(windowBackgroundColor(c.cfg))

	start := time.Now()
	for _, p := range c.panes {
		if p.Dirty {
			p.Texture.Render(p.Term)
			p.Dirty = false
		}
	}
	renderTime = time.Since(start)

	if c.transition != nil {
		c.drawTransition(screen)
	} else {
		c.drawWorkspace(screen, c.currentWorkspace, 0)
	}

	return renderTime
}

func (c *Client) drawTransition(screen *ebiten.Image) {
	t := c.transition
	prog := t.progress.Value()
	// Incoming (to) slides in from the direction side; outgoing (from)
	// slides out the opposite way, both proportional to progress.
	outOffset := prog * c.winW * t.direction
	inOffset := (1 - prog) * c.winW * t.direction

	c.drawWorkspace(screen, t.from, outOffset)
	c.drawWorkspace(screen, t.to, -inOffset)
}

// drawWorkspace draws every visible pane in ws in four explicit passes
// — all shadows, all pane bodies, then the focused pane's cursor — over
// a stable (sorted by ID, not Go's randomized map iteration) pane
// order, rather than drawing each pane's shadow+body+cursor together
// before moving to the next. Interleaving them let one pane's shadow
// land on top of an already-painted neighbor (or itself be covered
// wrongly), since draw order followed random map iteration; see
// render.DrawPaneShadow's doc comment for the shadow pass specifically.
func (c *Client) drawWorkspace(screen *ebiten.Image, ws int, xOffset float64) {
	unfocusedColor := parseHexColor(c.cfg.Border.UnfocusedColor)
	gradA := parseHexColor(c.cfg.Border.GradientColorA)
	gradB := parseHexColor(c.cfg.Border.GradientColorB)
	bg := parseHexColor(c.cfg.Colors.Background)
	shadowColor := color.Black

	panes := c.panesInWorkspace(ws)
	ids := make([]uint32, 0, len(panes))
	for id := range panes {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	draws := make([]render.PaneDraw, len(ids))
	for i, id := range ids {
		p := panes[id]
		focus := p.BorderFocus.Value()
		brightness := lerpF(c.cfg.Border.UnfocusedBrightness, 1.0, focus)
		saturation := lerpF(c.cfg.Border.UnfocusedSaturation, 1.0, focus)
		borderWidth := lerpF(c.cfg.Border.UnfocusedWidth*c.scale, c.cfg.Border.FocusedWidth*c.scale, focus)
		// Steady glow while focused, plus a brief flare that decays
		// just after a focus change (PulseGlow jumps to 1 and eases
		// back to 0 — see setFocus).
		glow := focus*0.6 + p.PulseGlow.Value()*0.8

		draws[i] = render.PaneDraw{
			Texture:         p.Texture.Image(),
			X:               p.X.Value() + xOffset,
			Y:               p.Y.Value(),
			W:               p.W.Value(),
			H:               p.H.Value(),
			CornerRadius:    c.cfg.Border.CornerRadius * c.scale,
			BorderWidth:     borderWidth,
			UnfocusedColor:  colorToFloats(unfocusedColor),
			GradientColorA:  colorToFloats(gradA),
			GradientColorB:  colorToFloats(gradB),
			Angle:           c.borderAngle,
			FocusAmount:     focus,
			BackgroundColor: bg,
			GlowStrength:    glow,
			Brightness:      brightness,
			Saturation:      saturation,
			Opacity:         p.Opacity.Value() * c.cfg.Colors.PaneOpacity,
			ShadowColor:     shadowColor,
			ShadowRadius:    c.cfg.Border.ShadowRadius * c.scale,
			ShadowOffsetY:   c.cfg.Border.ShadowOffsetY * c.scale,
			DeviceScale:     c.scale,
			Scale:           p.Scale.Value(),
			Filtering:       !p.Scale.Done(),
		}
	}

	// Pass 1: every pane's shadow, accumulated into a shared scratch
	// layer with a max blend (so two shadows overlapping in a gap take
	// the stronger one instead of compounding darker than either
	// alone), then composited onto the screen once with ordinary
	// alpha-over blending.
	c.ensureShadowScratch(screen.Bounds().Dx(), screen.Bounds().Dy())
	c.shadowScratch.Clear()
	for _, pd := range draws {
		render.DrawPaneShadow(c.shadowScratch, c.shaders.Shadow, pd, &render.BlendMax)
	}
	screen.DrawImage(c.shadowScratch, nil)

	// Pass 2: every pane's body (background/border/glow + content). Each
	// pane's own background fill is opaque by default (see
	// BackgroundOpacity), which is what "clips" that pane's and its
	// neighbors' shadows out of its interior — painted strictly after
	// every shadow, nothing drawn in pass 1 is visible once pass 2 is
	// done except whatever a translucent background intentionally lets
	// show through.
	for _, pd := range draws {
		render.DrawPane(screen, c.shaders, pd)
	}

	// Pass 3: the focused pane's cursor, drawn last so it's never
	// covered by any pane's body.
	for _, id := range ids {
		if id != c.focused {
			continue
		}
		p := panes[id]
		if p.Term.CursorHidden() {
			continue
		}
		c.drawCursorTrail(screen, p, xOffset)
		c.drawCursor(screen, p, xOffset)
	}
}

// ensureShadowScratch (re)allocates shadowScratch when the screen size
// changes (window resize/Retina scale change) or on first use.
func (c *Client) ensureShadowScratch(w, h int) {
	if c.shadowScratch != nil {
		b := c.shadowScratch.Bounds()
		if b.Dx() == w && b.Dy() == h {
			return
		}
	}
	c.shadowScratch = ebiten.NewImage(w, h)
}

// paneScaleCenter returns the center point and current Scale factor a
// pane's body is drawn around (see render.DrawPane), so the cursor and
// its trail — drawn separately via plain vector primitives, not
// render.DrawPane's shaders — can be scaled in lockstep with the pane
// around that same point instead of computing their own transform.
func paneScaleCenter(p *Pane, xOffset float64) (cx, cy, scale float64) {
	cx = p.X.Value() + xOffset + p.W.Value()/2
	cy = p.Y.Value() + p.H.Value()/2
	return cx, cy, p.Scale.Value()
}

func (c *Client) drawCursorTrail(screen *ebiten.Image, p *Pane, xOffset float64) {
	if len(p.CursorTrail) == 0 {
		return
	}
	cw, ch := p.Texture.CellSize()
	centerX, centerY, scale := paneScaleCenter(p, xOffset)
	r, g, b, _ := parseHexColor(c.cfg.Border.FocusedColor).RGBA()
	for _, s := range p.CursorTrail {
		t := 1 - s.age/cursorTrailLifetime // 1 = just recorded, 0 = about to expire
		if t <= 0 {
			continue
		}
		// color.RGBA's fields are alpha-premultiplied by convention, so
		// the RGB channels must be scaled down along with A, not left
		// at full brightness with only A reduced.
		af := t * 0.35
		faded := color.RGBA{
			R: uint8(float64(r>>8) * af), G: uint8(float64(g>>8) * af), B: uint8(float64(b>>8) * af),
			A: uint8(af * 0xff),
		}
		px, py := render.CenterScalePoint(centerX, centerY, scale, p.X.Value()+xOffset+s.x, p.Y.Value()+s.y)
		vector.FillRect(screen, float32(px), float32(py), float32(cw*scale), float32(ch*scale), faded, false)
	}
}

func (c *Client) drawCursor(screen *ebiten.Image, p *Pane, xOffset float64) {
	cw, ch := p.Texture.CellSize()
	centerX, centerY, scale := paneScaleCenter(p, xOffset)
	cx, cy := render.CenterScalePoint(centerX, centerY, scale, p.X.Value()+xOffset+p.CursorX.Value(), p.Y.Value()+p.CursorY.Value())
	cw, ch = cw*scale, ch*scale
	// A fixed "2" was a 2-physical-pixel-wide stroke on a standard-DPI
	// display but a relatively hairline-thin one once everything else
	// renders at native Retina resolution; scale and snap it to a whole
	// pixel like every other stroke width in this renderer.
	strokeW := float32(math.Max(math.Round(2*c.scale*scale), 1))

	style, _ := p.Term.CursorStyle()
	clr := parseHexColor(c.cfg.Border.FocusedColor)

	switch style {
	case vt.CursorUnderline:
		y := float32(cy) + float32(ch) - strokeW
		vector.StrokeLine(screen, float32(cx), y, float32(cx+cw), y, strokeW, clr, false)
	case vt.CursorBar:
		vector.StrokeLine(screen, float32(cx), float32(cy), float32(cx), float32(cy+ch), strokeW, clr, false)
	default: // CursorBlock
		var cs ebiten.ColorScale
		cs.ScaleWithColor(clr)
		cs.ScaleAlpha(0.5)
		vector.FillRect(screen, float32(cx), float32(cy), float32(cw), float32(ch), clr, false)
	}
}

// windowBackgroundColor applies Colors.WindowOpacity to the window's
// own background fill (behind/around panes), so the desktop shows
// through faintly when combined with ebiten.RunGameOptions{
// ScreenTransparent: true} — a Hyprland-style translucent window,
// ported to bloo's single window-level compositor. Pane content
// itself stays fully opaque (see drawWorkspace's own bg).
//
// This fill is also exactly what's visible in the gaps between panes
// (nothing else draws there), so BackgroundOpacity — "pane backgrounds
// and gaps" — multiplies in too, independent of and on top of
// WindowOpacity, the same way PaneOpacity and the pane fade-animation's
// own Opacity already multiply together elsewhere in this file.
func windowBackgroundColor(cfg *config.Config) color.Color {
	c := parseHexColor(cfg.Colors.Background)
	r, g, b, _ := c.RGBA()
	// 0 is a legitimate, intentional value here (fully clear chrome,
	// the default) — unlike PaneOpacity, there is no "unset" sentinel
	// to recover, so this does not fall back to 1 when alpha is 0.
	alpha := cfg.Colors.WindowOpacity * cfg.Colors.BackgroundOpacity
	return color.RGBA{
		R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8),
		A: uint8(alpha * 0xff),
	}
}

func lerpF(a, b, t float64) float64 { return a + (b-a)*t }

func lerpColor(a, b color.Color, t float64) color.Color {
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return color.RGBA{
		R: uint8(lerpF(float64(ar>>8), float64(br>>8), t)),
		G: uint8(lerpF(float64(ag>>8), float64(bg>>8), t)),
		B: uint8(lerpF(float64(ab>>8), float64(bb>>8), t)),
		A: uint8(lerpF(float64(aa>>8), float64(ba>>8), t)),
	}
}

func colorToFloats(c color.Color) [4]float32 {
	r, g, b, a := c.RGBA()
	return [4]float32{float32(r) / 0xffff, float32(g) / 0xffff, float32(b) / 0xffff, float32(a) / 0xffff}
}
