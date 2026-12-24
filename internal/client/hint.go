package client

import (
	"image/color"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/anim"
	"bloo/internal/render"
	"bloo/internal/vt"
)

// hintDelay lets a closing pane finish, and startup attach, first.
const hintDelay = 400 * time.Millisecond

// emptyHint is a small pill naming the new-pane key. Without it a
// workspace with no panes is an invisible window.
type emptyHint struct {
	emptyFor time.Duration
	alpha    *anim.AnimatedValue
	texture  *render.PaneTexture
	atlas    *render.Atlas // the one texture was built with
}

func (c *Client) updateHint(dt time.Duration) (stillAnimating bool) {
	h := &c.hint
	if h.alpha == nil {
		h.alpha = anim.NewBezier(0, anim.Snappy, 0)
	}
	h.alpha.Advance(dt.Seconds())

	empty := c.workspaces[c.currentWorkspace] == nil && len(c.pending) == 0 && !c.dialing && c.wantOpen == 0
	if !empty {
		h.emptyFor = 0
	} else if h.emptyFor < hintDelay {
		h.emptyFor += dt
	}
	target := 0.0
	if h.emptyFor >= hintDelay {
		target = 1
	}
	h.alpha.Reconfigure(anim.Snappy, 0.25)
	if c.cfg.Animation.Enabled {
		h.alpha.SetTarget(target)
	} else {
		h.alpha.Jump(target)
	}
	return !h.alpha.Done() || (empty && h.emptyFor < hintDelay)
}

func (c *Client) hintText() string {
	chords := defaultChords[ActionNewPane]
	if c.dispatcher != nil {
		chords = c.dispatcher.chords[ActionNewPane]
	}
	if len(chords) == 0 {
		return "No panes here"
	}
	key := "Cmd+"
	if chords[0].ctrl {
		key += "Ctrl+"
	}
	if chords[0].shift {
		key += "Shift+"
	}
	return key + strings.TrimPrefix(chords[0].key.String(), "Digit") + " for a new pane"
}

func (c *Client) drawHint(screen *ebiten.Image) {
	h := &c.hint
	if h.alpha == nil || h.alpha.Value() <= 0 {
		return
	}
	fg, bg := parseHexColor(c.cfg.Colors.Foreground), parseHexColor(c.cfg.Colors.Background)
	if h.texture == nil || h.atlas != c.atlas {
		text := c.hintText()
		term := vt.NewGhosttyTerminal(utf8.RuneCountInString(text)+1, 1)
		term.SetDefaultColors(bg, fg)
		term.Write([]byte(text))
		padding, line := paneTextureMetrics(c.cfg, c.scale)
		h.texture = render.NewPaneTexture(c.atlas, utf8.RuneCountInString(text), 1, fg, bg, padding, line)
		h.texture.Render(term)
		h.atlas = c.atlas
		term.Close()
	}
	w, ht := h.texture.PixelSize()
	unfocused := parseHexColor(c.cfg.Border.UnfocusedColor)
	draws := []render.PaneDraw{{
		Texture: h.texture.Image(),
		X:       float64((int(c.winW) - w) / 2), Y: float64((int(c.winH) - ht) / 2),
		W: float64(w), H: float64(ht),
		CornerRadius: float64(ht) / 2, BorderWidth: c.cfg.Border.UnfocusedWidth * c.scale,
		BackgroundColor: bg, BackgroundOpacity: 0.8,
		UnfocusedColor: unfocused, GradientColorA: unfocused, GradientColorB: unfocused,
		Brightness: 1, Saturation: 1, Opacity: h.alpha.Value(), DeviceScale: c.scale,
		ShadowColor: color.Black, ShadowRadius: c.cfg.Border.ShadowRadius * c.scale,
		ShadowOpacity: c.cfg.Border.ShadowOpacity, ShadowOffsetY: c.cfg.Border.ShadowOffsetY * c.scale,
	}}
	c.ensureShadowScratch(screen.Bounds().Dx(), screen.Bounds().Dy())
	c.shaders.DrawShadows(screen, c.shadowScratch, draws)
	c.shaders.DrawPane(screen, &draws[0])
}
