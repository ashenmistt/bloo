package client

import (
	"image"
	"image/color"
	"math"
	"sort"
	"time"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/config"
	"bloo/internal/render"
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
		c.drawPanes(screen, c.appendWorkspacePanes(nil, c.currentWorkspace, 0))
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

	panes := c.appendWorkspacePanes(nil, t.from, outOffset)
	panes = c.appendWorkspacePanes(panes, t.to, -inOffset)
	c.drawPanes(screen, panes)
}

// placedPane is a pane plus its workspace's current slide offset.
type placedPane struct {
	*Pane
	xOffset float64
	layer   int
}

// Paint order, bottom to top. Panes within a layer go by ID.
const (
	layerClosing = iota
	layerNormal
	layerOpening
)

func (c *Client) appendWorkspacePanes(dst []placedPane, ws int, xOffset float64) []placedPane {
	for id, p := range c.panes {
		if p.Workspace != ws {
			continue
		}
		layer := layerNormal
		if c.closing[id] {
			layer = layerClosing
		} else if !p.Scale.Done() {
			layer = layerOpening
		}
		dst = append(dst, placedPane{Pane: p, xOffset: xOffset, layer: layer})
	}
	return dst
}

// drawPanes draws all shadows, then all bodies, then the cursor. Panes
// from every visible workspace must come in one call, or a later set's
// shadows would land on an earlier set's panes.
func (c *Client) drawPanes(screen *ebiten.Image, panes []placedPane) {
	sort.Slice(panes, func(i, j int) bool {
		if panes[i].layer != panes[j].layer {
			return panes[i].layer < panes[j].layer
		}
		return panes[i].ID < panes[j].ID
	})

	style := render.PaneDraw{
		CornerRadius:   c.cfg.Border.CornerRadius * c.scale,
		UnfocusedColor: parseHexColor(c.cfg.Border.UnfocusedColor),
		GradientColorA: parseHexColor(c.cfg.Border.GradientColorA),
		GradientColorB: parseHexColor(c.cfg.Border.GradientColorB),
		Angle:          c.borderAngle,
		DeviceScale:    c.scale,
		ShadowColor:    color.Black,
		ShadowRadius:   c.cfg.Border.ShadowRadius * c.scale,
		ShadowOpacity:  c.cfg.Border.ShadowOpacity,
		ShadowOffsetY:  c.cfg.Border.ShadowOffsetY * c.scale,
	}
	draws := make([]render.PaneDraw, len(panes))
	for i, p := range panes {
		draws[i] = c.paneDraw(style, p)
	}

	c.ensureShadowScratch(screen.Bounds().Dx(), screen.Bounds().Dy())
	c.shaders.DrawShadows(screen, c.shadowScratch, draws)
	for i := range draws {
		c.shaders.DrawPane(screen, &draws[i])
	}

	for _, p := range panes {
		if p.ID == c.focused {
			c.drawCursorTrail(screen, p.Pane, p.xOffset)
			c.drawCursor(screen, p.Pane, p.xOffset)
		}
	}
}

// paneDraw fills in one pane's animated state on top of the shared style.
func (c *Client) paneDraw(d render.PaneDraw, p placedPane) render.PaneDraw {
	cfg := c.cfg
	focus := p.BorderFocus.Value()

	d.Texture = p.Texture.Image()
	d.X, d.Y, d.W, d.H = p.X.Value()+p.xOffset, p.Y.Value(), p.W.Value(), p.H.Value()
	if p.xOffset == 0 && p.RectSettled() {
		// Whole pixels at rest keep text an exact copy of its texture.
		right, bottom := math.Round(d.X+d.W), math.Round(d.Y+d.H)
		d.X, d.Y = math.Round(d.X), math.Round(d.Y)
		d.W, d.H = right-d.X, bottom-d.Y
	}
	d.BorderWidth = lerpF(cfg.Border.UnfocusedWidth, cfg.Border.FocusedWidth, focus) * c.scale
	d.BackgroundColor = p.Texture.Background()
	d.BackgroundOpacity = lerpF(cfg.Colors.UnfocusedBackgroundOpacity, cfg.Colors.BackgroundOpacity, focus)
	d.FocusAmount = focus
	// A faint steady glow, plus a brief flare just after a focus change.
	d.GlowStrength = focus*0.10 + p.PulseGlow.Value()*0.16
	d.Brightness = lerpF(cfg.Border.UnfocusedBrightness, 1, focus)
	d.Saturation = lerpF(cfg.Border.UnfocusedSaturation, 1, focus)
	d.Opacity = p.Opacity.Value() * cfg.Colors.PaneOpacity
	d.Scale = p.Scale.Value()
	return d
}

// ensureShadowScratch (re)allocates shadowScratch when the screen size
// changes (window resize/Retina scale change) or on first use.
func (c *Client) ensureShadowScratch(w, h int) {
	if c.shadowScratch != nil {
		b := c.shadowScratch.Bounds()
		if b.Dx() == w && b.Dy() == h {
			return
		}
		c.shadowScratch.Deallocate()
	}
	c.shadowScratch = ebiten.NewImageWithOptions(image.Rect(0, 0, w, h), &ebiten.NewImageOptions{Unmanaged: true})
}

// windowBackgroundColor is what shows in the gaps between panes. At the
// default WindowOpacity of 0 that is nothing at all: the desktop shows
// through untouched.
func windowBackgroundColor(cfg *config.Config) color.Color {
	r, g, b, _ := parseHexColor(cfg.Colors.Background).RGBA()
	alpha := cfg.Colors.WindowOpacity * cfg.Colors.BackgroundOpacity
	return color.NRGBA{
		R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8),
		A: uint8(math.Round(min(max(alpha, 0), 1) * 0xff)),
	}
}

func lerpF(a, b, t float64) float64 { return a + (b-a)*t }
