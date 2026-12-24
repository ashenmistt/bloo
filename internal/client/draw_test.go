package client

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/anim"
	"bloo/internal/config"
	"bloo/internal/render"
	"bloo/internal/rendertest"
)

func TestMain(m *testing.M) { rendertest.Main(m) }

func newDrawClient(t *testing.T, w, h, scale float64) *Client {
	t.Helper()
	cfg := config.Default()
	atlas, err := render.NewAtlas(cfg.Font.Size*scale, cfg.Font.LineHeight)
	if err != nil {
		t.Fatal(err)
	}
	shaders, err := render.NewShaders()
	if err != nil {
		t.Fatal(err)
	}
	return &Client{
		cfg: cfg, atlas: atlas, shaders: shaders, scale: scale, winW: w, winH: h,
		panes: map[uint32]*Pane{}, currentWorkspace: 1,
	}
}

func (c *Client) addTestPane(t *testing.T, id uint32, ws int, x, y, w, h float64, text string) *Pane {
	t.Helper()
	cw, ch := c.atlas.CellSize()
	pad := 2 * c.cfg.Font.InnerPadding * c.scale
	p := NewPane(id, ws, "/", int((w-pad)/cw), int((h-pad)/ch), c.atlas, x, y, w, h, c.cfg, c.scale, nil)
	t.Cleanup(func() { p.Term.Close() })
	p.Term.Write([]byte(text))
	c.panes[id] = p
	return p
}

func (c *Client) drawPixels() *image.RGBA {
	screen := ebiten.NewImageWithOptions(image.Rect(0, 0, int(c.winW), int(c.winH)), &ebiten.NewImageOptions{Unmanaged: true})
	defer screen.Deallocate()
	c.Draw(screen)
	return rendertest.Pixels(screen)
}

// background is a pane's expected colour where it has no text.
func (c *Client) background(opacity float64) color.RGBA {
	r, g, b, _ := parseHexColor(c.cfg.Colors.Background).RGBA()
	k := func(v uint32) uint8 { return uint8(math.Round(float64(v>>8) * opacity)) }
	return color.RGBA{k(r), k(g), k(b), uint8(math.Round(255 * opacity))}
}

func near(a, b color.RGBA) bool {
	d := func(x, y uint8) bool { return max(x, y)-min(x, y) <= 1 }
	return d(a.R, b.R) && d(a.G, b.G) && d(a.B, b.B) && d(a.A, b.A)
}

func TestGapsAreClear(t *testing.T) {
	c := newDrawClient(t, 400, 300, 1)
	c.cfg.Border.ShadowOpacity = 0
	c.addTestPane(t, 1, 1, 50, 50, 300, 200, "")
	img := c.drawPixels()
	if got := img.RGBAAt(20, 20); got != (color.RGBA{}) {
		t.Fatalf("gap = %v, want nothing", got)
	}

	c.cfg.Colors.WindowOpacity = 0.5
	want := c.background(0.5 * c.cfg.Colors.BackgroundOpacity)
	if got := c.drawPixels().RGBAAt(20, 20); !near(got, want) {
		t.Fatalf("translucent gap = %v, want premultiplied %v", got, want)
	}
}

func TestBackgroundOpacityFollowsFocus(t *testing.T) {
	c := newDrawClient(t, 400, 300, 1)
	p := c.addTestPane(t, 1, 1, 50, 50, 300, 200, "")
	for focus, opacity := range map[float64]float64{0: 0.62, 0.5: 0.67, 1: 0.72} {
		p.BorderFocus.Jump(focus)
		if got, want := c.drawPixels().RGBAAt(200, 150), c.background(opacity); !near(got, want) {
			t.Errorf("focus %v: background = %v, want %v", focus, got, want)
		}
	}
	c.cfg.Colors.PaneOpacity = 0.5
	p.BorderFocus.Jump(1)
	if got, want := c.drawPixels().RGBAAt(200, 150), c.background(0.36); !near(got, want) {
		t.Errorf("PaneOpacity 0.5: background = %v, want %v", got, want)
	}
}

func TestPaintOrder(t *testing.T) {
	c := newDrawClient(t, 400, 300, 1)
	for id := uint32(1); id <= 4; id++ {
		c.addTestPane(t, id, 1, 50, 50, 300, 200, "")
	}
	c.panes[4].closing = true
	c.panes[1].Scale = anim.NewBezier(0.9, anim.Snappy, 1)
	c.panes[1].Scale.SetTarget(1)
	panes := c.appendWorkspacePanes(nil, 1, 0)
	// Drawing sorts in place.
	c.drawPanes(ebiten.NewImage(400, 300), panes)
	var got []uint32
	for _, p := range panes {
		got = append(got, p.ID)
	}
	if fmt.Sprint(got) != "[4 2 3 1]" {
		t.Fatalf("paint order = %v, want closing 4, then 2 3, then opening 1", got)
	}
}

// TestTransitionShadows slides two workspaces past each other so their
// panes come close: neither may darken the other.
func TestTransitionShadows(t *testing.T) {
	c := newDrawClient(t, 400, 300, 1)
	c.addTestPane(t, 1, 1, 4, 50, 392, 200, "")
	c.addTestPane(t, 2, 2, 4, 50, 392, 200, "")
	c.transition = &wsTransition{from: 1, to: 2, progress: 0.5, direction: 1}
	img := c.drawPixels()
	want := c.background(0.62)
	for _, x := range []int{20, 193, 206, 380} {
		if got := img.RGBAAt(x, 150); !near(got, want) {
			t.Errorf("x=%d: %v, want clean glass %v", x, got, want)
		}
	}
	if got := img.RGBAAt(200, 150); got.A == 0 || got.R != 0 {
		t.Errorf("between workspaces: %v, want shadow", got)
	}
}

const sceneShell = "\x1b[1;32muser\x1b[0m \x1b[34m~/multiplexerProj/bloo\x1b[0m \x1b[35mon  master\x1b[0m\r\n" +
	"\x1b[32m❯\x1b[0m git log --oneline -5\r\n" +
	"\x1b[33md09ffef\x1b[0m \x1b[36m(HEAD -> master)\x1b[0m Add cursor trail\r\n" +
	"\x1b[33m1e113b7\x1b[0m Render at native resolution\r\n" +
	"\x1b[33m8ac21f0\x1b[0m Frosted panes over a clear window\r\n\r\n" +
	"\x1b[32m❯\x1b[0m go test ./...\r\n" +
	"\x1b[32mok  \x1b[0m bloo/internal/render  \x1b[2m1.224s\x1b[0m\r\n" +
	"\x1b[32mok  \x1b[0m bloo/internal/client  \x1b[2m0.871s\x1b[0m\r\n" +
	"\x1b[41;97m FAIL \x1b[0m \x1b[42;30m PASS \x1b[0m \x1b[7m reverse \x1b[0m \x1b[4munderline\x1b[0m\r\n\r\n" +
	"\x1b[32m❯\x1b[0m "

const sceneCode = "\x1b[2m 1\x1b[0m \x1b[35mpackage\x1b[0m render\r\n\x1b[2m 2\x1b[0m\r\n" +
	"\x1b[2m 3\x1b[0m \x1b[90m// DrawPane composites one pane.\x1b[0m\r\n" +
	"\x1b[2m 4\x1b[0m \x1b[35mfunc\x1b[0m \x1b[34mDrawPane\x1b[0m(dst *\x1b[33mImage\x1b[0m) {\r\n" +
	"\x1b[2m 5\x1b[0m   \x1b[35mif\x1b[0m alpha <= \x1b[31m0\x1b[0m {\r\n" +
	"\x1b[2m 6\x1b[0m     \x1b[35mreturn\x1b[0m\r\n\x1b[2m 7\x1b[0m   }\r\n" +
	"\x1b[2m 8\x1b[0m   name := \x1b[32m\"glass\"\x1b[0m\r\n\x1b[2m 9\x1b[0m }\r\n"

// TestScene draws a realistic window and, with BLOO_SCENE_DIR set, saves
// it over several wallpapers for looking at.
func TestScene(t *testing.T) {
	dir := os.Getenv("BLOO_SCENE_DIR")
	if dir == "" {
		t.Skip("set BLOO_SCENE_DIR to write PNGs")
	}
	const w, h = 1800, 1120
	c := newDrawClient(t, w, h, 2)
	c.borderAngle = 0.7
	c.focused = 1
	c.addTestPane(t, 1, 1, 24, 24, 870, 1072, sceneShell).BorderFocus.Jump(1)
	c.addTestPane(t, 2, 1, 906, 24, 870, 530, sceneCode)
	closing := c.addTestPane(t, 3, 1, 906, 566, 870, 530, sceneShell)
	closing.Opacity.Jump(0.5)
	closing.Scale.Jump(0.93)
	closing.closing = true
	img := c.drawPixels()

	for name, wallpaper := range map[string]func(x, y float64) [3]float64{
		"colourful": func(x, y float64) [3]float64 {
			a := 0.5 + 0.5*math.Sin(5*x+3*y+math.Sin(6*y))
			b := 0.5 + 0.5*math.Sin(4*y-3*x+1.5+math.Sin(5*x))
			return [3]float64{0.95*a + 0.1*(1-a), 0.35*b + 0.25*a + 0.1, 0.45 + 0.5*(1-a)*b}
		},
		"white": func(x, y float64) [3]float64 { return [3]float64{0.96, 0.96, 0.95} },
		"dark":  func(x, y float64) [3]float64 { return [3]float64{0.05 + 0.05*y, 0.06, 0.09 + 0.05*x} },
	} {
		out := image.NewRGBA(img.Bounds())
		for y := range h {
			for x := range w {
				bg, fg := wallpaper(float64(x)/w, float64(y)/h), img.RGBAAt(x, y)
				k := 255 - float64(fg.A)
				out.SetRGBA(x, y, color.RGBA{
					uint8(float64(fg.R) + bg[0]*k + 0.5), uint8(float64(fg.G) + bg[1]*k + 0.5), uint8(float64(fg.B) + bg[2]*k + 0.5), 255,
				})
			}
		}
		rendertest.WritePNG(t, filepath.Join(dir, "scene-"+name+".png"), out)
		zoom := image.NewRGBA(image.Rect(0, 0, 1200, 900))
		for y := range 900 {
			for x := range 1200 {
				zoom.SetRGBA(x, y, out.RGBAAt(750+x/4, 440+y/4))
			}
		}
		rendertest.WritePNG(t, filepath.Join(dir, "zoom-"+name+".png"), zoom)
	}
}

func TestGlassHidesPanesBelow(t *testing.T) {
	c := newDrawClient(t, 400, 300, 1)
	c.cfg.Border.ShadowOpacity = 0
	c.addTestPane(t, 1, 1, 50, 50, 300, 200, "\x1b[41m\x1b[2J").closing = true
	top := c.addTestPane(t, 2, 1, 50, 50, 300, 200, "")
	at := func() color.RGBA { return c.drawPixels().RGBAAt(300, 200) }

	if got, want := at(), c.background(c.cfg.Colors.UnfocusedBackgroundOpacity); !near(got, want) {
		t.Fatalf("glass over another pane = %v, want it over nothing: %v", got, want)
	}
	c.panes[1].Opacity.Jump(0)
	alone := at()
	c.panes[1].Opacity.Jump(1)
	top.Opacity.Jump(0)
	below := at()
	top.Opacity.Jump(0.5)
	if got := at().R; math.Abs(float64(got)-(float64(alone.R)+float64(below.R))/2) > 2 {
		t.Fatalf("half faded red = %d, want midway between %d and %d", got, alone.R, below.R)
	}
}
