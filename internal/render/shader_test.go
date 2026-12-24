package render

import (
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/rendertest"
)

func TestMain(m *testing.M) { rendertest.Main(m) }

const dstW, dstH = 400, 300

var (
	testBg     = color.RGBA{0x20, 0x40, 0x60, 0xff}
	testBorder = color.RGBA{0xf0, 0xa0, 0x50, 0xff}
)

// eachDestination runs f against a destination that shares an atlas (at
// a nonzero offset) and one with its own texture, like the real screen.
func eachDestination(t *testing.T, f func(t *testing.T, s *Shaders, dst, scratch *ebiten.Image)) {
	s, err := NewShaders()
	if err != nil {
		t.Fatalf("NewShaders: %v", err)
	}
	pad := ebiten.NewImage(37, 53)
	pad.Fill(color.White)
	scratch := ebiten.NewImage(dstW, dstH)
	t.Run("atlas", func(t *testing.T) {
		f(t, s, ebiten.NewImage(dstW, dstH), scratch)
	})
	t.Run("unmanaged", func(t *testing.T) {
		f(t, s, ebiten.NewImageWithOptions(image.Rect(0, 0, dstW, dstH), &ebiten.NewImageOptions{Unmanaged: true}), scratch)
	})
}

// testPane has an opaque white block, standing in for text, at texel
// 40..80 of an otherwise transparent texture.
func testPane() PaneDraw {
	tex := ebiten.NewImage(200, 150)
	tex.SubImage(image.Rect(40, 40, 80, 80)).(*ebiten.Image).Fill(color.White)
	return PaneDraw{
		Texture: tex, X: 100, Y: 70, W: 200, H: 150,
		CornerRadius: 20, BorderWidth: 4,
		BackgroundColor: testBg, BackgroundOpacity: 0.72,
		UnfocusedColor: testBorder, GradientColorA: testBorder, GradientColorB: testBorder,
		Brightness: 1, Saturation: 1, Opacity: 1, Scale: 1, DeviceScale: 2,
		ShadowColor: color.Black, ShadowRadius: 30, ShadowOpacity: 0.8,
	}
}

func composite(s *Shaders, dst, scratch *ebiten.Image, panes ...PaneDraw) *image.RGBA {
	dst.Clear()
	s.DrawShadows(dst, scratch, panes)
	for i := range panes {
		s.DrawPane(dst, &panes[i])
	}
	return rendertest.Pixels(dst)
}

func scaleColor(c color.RGBA, k float64) color.RGBA {
	f := func(v uint8) uint8 { return uint8(math.Round(float64(v) * k)) }
	return color.RGBA{f(c.R), f(c.G), f(c.B), f(c.A)}
}

func expect(t *testing.T, what string, got, want color.RGBA, tolerance int) {
	t.Helper()
	for i, d := range [4]int{int(got.R) - int(want.R), int(got.G) - int(want.G), int(got.B) - int(want.B), int(got.A) - int(want.A)} {
		if d > tolerance || d < -tolerance {
			t.Errorf("%s = %v, want %v (channel %d off by %d)", what, got, want, i, d)
			return
		}
	}
}

func TestLayersAndGroupOpacity(t *testing.T) {
	eachDestination(t, func(t *testing.T, s *Shaders, dst, scratch *ebiten.Image) {
		p := testPane()
		full := composite(s, dst, scratch, p)

		glass := full.RGBAAt(250, 180)
		expect(t, "default background", glass, scaleColor(testBg, 0.72), 1)
		expect(t, "text", full.RGBAAt(160, 130), color.RGBA{255, 255, 255, 255}, 0)
		expect(t, "border", full.RGBAAt(200, 71), testBorder, 0)
		shadow := full.RGBAAt(200, 225)
		if shadow.A < 40 || shadow.R != 0 {
			t.Errorf("shadow below pane = %v, want visible black", shadow)
		}
		expect(t, "rounded-off corner has no pane", full.RGBAAt(100, 70), color.RGBA{A: full.RGBAAt(100, 70).A}, 0)
		expect(t, "far gap", full.RGBAAt(2, 2), color.RGBA{}, 0)

		p.Opacity = 0.5
		half := composite(s, dst, scratch, p)
		for _, c := range []struct {
			what string
			x, y int
		}{{"border", 200, 71}, {"text", 160, 130}, {"shadow", 200, 225}, {"shadow", 90, 140}} {
			expect(t, "half-faded "+c.what, half.RGBAAt(c.x, c.y), scaleColor(full.RGBAAt(c.x, c.y), 0.5), 1)
		}

		// Without shadows every pixel, glass and edge AA included, must
		// be exactly half.
		p.ShadowOpacity, p.Opacity, p.GlowStrength = 0, 1, 0.3
		full = composite(s, dst, scratch, p)
		p.Opacity = 0.5
		half = composite(s, dst, scratch, p)
		for y := range dstH {
			for x := range dstW {
				expect(t, "half-faded pixel", half.RGBAAt(x, y), scaleColor(full.RGBAAt(x, y), 0.5), 1)
			}
			if t.Failed() {
				return
			}
		}
	})
}

func TestShadowStaysOutsidePanes(t *testing.T) {
	eachDestination(t, func(t *testing.T, s *Shaders, dst, scratch *ebiten.Image) {
		// Two neighbours, each inside the other's shadow, all but
		// invisible themselves.
		a, b := testPane(), testPane()
		a.X, a.W, b.X, b.W = 30, 160, 202, 160
		dst.Clear()
		s.DrawShadows(dst, scratch, []PaneDraw{a, b})
		got := rendertest.Pixels(dst)
		for _, p := range []PaneDraw{a, b} {
			x0, y0, x1, y1 := int(p.X), int(p.Y), int(p.X+p.W), int(p.Y+p.H)
			for y := y0; y < y1; y++ {
				inset := 0
				if y < y0+20 || y >= y1-20 {
					inset = 20 // skip the rounded corners
				}
				for x := x0 + inset; x < x1-inset; x++ {
					if c := got.RGBAAt(x, y); c.A != 0 {
						t.Fatalf("shadow %v inside pane at %d,%d", c, x, y)
					}
				}
			}
		}
		if got.RGBAAt(196, 145).A == 0 {
			t.Fatal("no shadow in the gap")
		}

		inA, inB := image.Pt(188, 145), image.Pt(204, 145)
		a.Opacity = 0
		dst.Clear()
		s.DrawShadows(dst, scratch, []PaneDraw{a, b})
		full := rendertest.Pixels(dst).RGBAAt(inA.X, inA.Y).A
		a.Opacity = 0.5
		dst.Clear()
		s.DrawShadows(dst, scratch, []PaneDraw{a, b})
		got = rendertest.Pixels(dst)
		if d := math.Abs(float64(got.RGBAAt(inA.X, inA.Y).A) - float64(full)/2); full < 20 || d > 1 {
			t.Errorf("neighbour's shadow inside half-faded pane = %d, want half of %d", got.RGBAAt(inA.X, inA.Y).A, full)
		}
		if c := got.RGBAAt(inB.X, inB.Y); c.A != 0 {
			t.Errorf("fading pane's shadow %v leaks into its neighbour", c)
		}
		if c := got.RGBAAt(110, 145); c.A != 0 {
			t.Errorf("half-faded pane shows its own shadow %v", c)
		}
	})
}

func TestShadowFalloffIsSmoothAndMonotonic(t *testing.T) {
	eachDestination(t, func(t *testing.T, s *Shaders, dst, scratch *ebiten.Image) {
		p := testPane()
		p.ShadowOpacity = 1
		dst.Clear()
		s.DrawShadows(dst, scratch, []PaneDraw{p})
		got := rendertest.Pixels(dst)
		sigma := p.ShadowRadius / 2
		prev := 256
		for x := int(p.X) - 1; x >= 0; x-- {
			a := int(got.RGBAAt(x, 145).A)
			if a > prev || (prev < 256 && prev-a > 9) {
				t.Fatalf("falloff jumps from %d to %d at x=%d", prev, a, x)
			}
			prev = a
			dist := p.X - float64(x) - 0.5
			want := 255 * 0.5 * math.Erfc(dist/(sigma*math.Sqrt2))
			if math.Abs(float64(a)-want) > 2 {
				t.Fatalf("shadow at distance %.1f = %d, want gaussian %.1f", dist, a, want)
			}
		}
		if prev != 0 {
			t.Fatalf("shadow is cut off at %d", prev)
		}
	})
}

func noiseTexture(w, h int) (*ebiten.Image, *image.RGBA) {
	rng := rand.New(rand.NewPCG(1, 2))
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range src.Pix {
		src.Pix[i] = uint8(rng.Uint32())
		if i%4 == 3 {
			src.Pix[i] = 255
		}
	}
	img := ebiten.NewImage(w, h)
	img.WritePixels(src.Pix)
	return img, src
}

func TestContentIsBitExactAtRest(t *testing.T) {
	eachDestination(t, func(t *testing.T, s *Shaders, dst, scratch *ebiten.Image) {
		tex, src := noiseTexture(200, 150)
		p := testPane()
		p.Texture, p.CornerRadius, p.BorderWidth, p.ShadowOpacity = tex, 0, 0, 0
		for _, size := range [][2]float64{{200, 150}, {200, 151}, {181, 133}, {230, 170}} {
			p.W, p.H = size[0], size[1]
			got := composite(s, dst, scratch, p)
			for y := range dstH {
				for x := range dstW {
					tx, ty := x-int(p.X), y-int(p.Y)
					want := color.RGBA{}
					if tx >= 0 && ty >= 0 && tx < int(p.W) && ty < int(p.H) {
						want = scaleColor(testBg, 0.72)
						if tx < 200 && ty < 150 {
							want = src.RGBAAt(tx, ty)
						}
					}
					tolerance := 0
					if want.A == 184 {
						tolerance = 1
					}
					expect(t, "pixel", got.RGBAAt(x, y), want, tolerance)
					if t.Failed() {
						t.Fatalf("at %d,%d, pane %vx%v", x, y, p.W, p.H)
					}
				}
			}
		}
	})
}

// TestFilteredEdges covers a solid texture packed next to loud
// neighbours: at any subpixel offset or scale, no foreign colour and no
// darkening may appear.
func TestFilteredEdges(t *testing.T) {
	eachDestination(t, func(t *testing.T, s *Shaders, dst, scratch *ebiten.Image) {
		var neighbours []*ebiten.Image
		for range 3 {
			n := ebiten.NewImage(200, 150)
			n.Fill(color.RGBA{255, 0, 0, 255})
			neighbours = append(neighbours, n)
		}
		tex := ebiten.NewImage(200, 150)
		tex.Fill(color.RGBA{0, 255, 0, 255})
		after := ebiten.NewImage(200, 150)
		after.Fill(color.RGBA{0, 0, 255, 255})
		neighbours = append(neighbours, after)

		p := testPane()
		p.Texture, p.CornerRadius, p.BorderWidth, p.ShadowOpacity = tex, 0, 0, 0
		p.BackgroundOpacity = 0
		for _, c := range []struct{ x, y, scale float64 }{{100.5, 70.25, 1}, {100.1, 70.9, 1}, {100, 70, 0.93}, {99.7, 70.3, 1.02}} {
			p.X, p.Y, p.Scale = c.x, c.y, c.scale
			got := composite(s, dst, scratch, p)
			for i := 0; i < len(got.Pix); i += 4 {
				if px := got.Pix[i : i+4]; px[0] != 0 || px[2] != 0 || px[1] != px[3] {
					t.Fatalf("%+v: fringe pixel %v at %d,%d", c, px, i/4%dstW, i/4/dstW)
				}
			}
			expect(t, "centre", got.RGBAAt(200, 145), color.RGBA{0, 255, 0, 255}, 0)
		}
		_ = neighbours
	})
}

// TestMotionIsSubpixel checks that a pane's covered area follows its
// size continuously, and that nothing snaps on arrival.
func TestMotionIsSubpixel(t *testing.T) {
	eachDestination(t, func(t *testing.T, s *Shaders, dst, scratch *ebiten.Image) {
		p := testPane()
		p.CornerRadius, p.ShadowOpacity, p.BackgroundOpacity = 0, 0, 1
		rowAlpha := func(img *image.RGBA) (sum float64) {
			for x := range dstW {
				sum += float64(img.RGBAAt(x, 145).A) / 255
			}
			return
		}
		for i := range 21 {
			p.X, p.W = 100+float64(i)*0.13, 200+float64(i)*0.1
			got := composite(s, dst, scratch, p)
			if d := math.Abs(rowAlpha(got) - p.W); d > 0.02 {
				t.Fatalf("X=%v W=%v covers %v", p.X, p.W, rowAlpha(got))
			}
		}

		p = testPane()
		rest := composite(s, dst, scratch, p)
		p.X, p.Scale = p.X+0.004, 1.00002
		almost := composite(s, dst, scratch, p)
		for i := range rest.Pix {
			if d := int(rest.Pix[i]) - int(almost.Pix[i]); d > 3 || d < -3 {
				t.Fatalf("settling snaps byte %d by %d", i, d)
			}
		}
	})
}

func BenchmarkEightPanes(b *testing.B) {
	s, err := NewShaders()
	if err != nil {
		b.Fatal(err)
	}
	opts := &ebiten.NewImageOptions{Unmanaged: true}
	dst := ebiten.NewImageWithOptions(image.Rect(0, 0, 2560, 1600), opts)
	scratch := ebiten.NewImageWithOptions(dst.Bounds(), opts)
	panes := make([]PaneDraw, 8)
	for i := range panes {
		p := testPane()
		p.Texture = ebiten.NewImage(630, 790)
		p.X, p.Y, p.W, p.H = float64(i%4)*640+5.3, float64(i/4)*800+5.7, 630, 790
		p.ShadowRadius, p.GlowStrength = 48, 0.2
		panes[i] = p
	}
	probe, px := ebiten.NewImageWithOptions(image.Rect(0, 0, 1, 1), opts), make([]byte, 4)
	b.ReportAllocs()
	for b.Loop() {
		dst.Clear()
		s.DrawShadows(dst, scratch, panes)
		for i := range panes {
			s.DrawPane(dst, &panes[i])
		}
		// Reading back waits for the GPU, so this is whole-frame cost.
		probe.DrawImage(dst, nil)
		probe.ReadPixels(px)
	}
}
