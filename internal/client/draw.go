package client

import (
	"image/color"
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

func (c *Client) drawWorkspace(screen *ebiten.Image, ws int, xOffset float64) {
	focusedColor := parseHexColor(c.cfg.Border.FocusedColor)
	unfocusedColor := parseHexColor(c.cfg.Border.UnfocusedColor)
	bg := parseHexColor(c.cfg.Colors.Background)

	for id, p := range c.panesInWorkspace(ws) {
		borderColor := lerpColor(unfocusedColor, focusedColor, p.BorderFocus.Value())
		brightness := lerpF(c.cfg.Border.UnfocusedBrightness, 1.0, p.BorderFocus.Value())
		borderWidth := lerpF(c.cfg.Border.UnfocusedWidth, c.cfg.Border.FocusedWidth, p.BorderFocus.Value())
		glow := p.BorderFocus.Value() * 0.6

		render.DrawPane(screen, c.shader, render.PaneDraw{
			Texture:         p.Texture.Image(),
			X:               p.X.Value() + xOffset,
			Y:               p.Y.Value(),
			W:               p.W.Value(),
			H:               p.H.Value(),
			CornerRadius:    c.cfg.Border.CornerRadius,
			BorderWidth:     borderWidth,
			BorderColor:     colorToFloats(borderColor),
			BackgroundColor: bg,
			GlowStrength:    glow,
			Brightness:      brightness,
			Opacity:         p.Opacity.Value() * c.cfg.Colors.PaneOpacity,
		})

		if id == c.focused && !p.Term.CursorHidden() {
			c.drawCursor(screen, p, xOffset)
		}
	}
}

func (c *Client) drawCursor(screen *ebiten.Image, p *Pane, xOffset float64) {
	cw, ch := p.Texture.CellSize()
	cx := p.X.Value() + xOffset + p.CursorX.Value()
	cy := p.Y.Value() + p.CursorY.Value()

	style, _ := p.Term.CursorStyle()
	clr := parseHexColor(c.cfg.Border.FocusedColor)

	switch style {
	case vt.CursorUnderline:
		vector.StrokeLine(screen, float32(cx), float32(cy+ch-2), float32(cx+cw), float32(cy+ch-2), 2, clr, false)
	case vt.CursorBar:
		vector.StrokeLine(screen, float32(cx), float32(cy), float32(cx), float32(cy+ch), 2, clr, false)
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
func windowBackgroundColor(cfg *config.Config) color.Color {
	c := parseHexColor(cfg.Colors.Background)
	r, g, b, _ := c.RGBA()
	alpha := cfg.Colors.WindowOpacity
	if alpha <= 0 {
		alpha = 1
	}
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
