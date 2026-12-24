// Package rendertest lets tests read back real rendered pixels.
package rendertest

import (
	"image"
	"image/png"
	"os"
	"testing"

	"github.com/hajimehoshi/ebiten/v2"
)

type game struct {
	m    *testing.M
	code int
}

func (g *game) Update() error {
	g.code = g.m.Run()
	return ebiten.Termination
}

func (*game) Draw(*ebiten.Image)         {}
func (*game) Layout(int, int) (int, int) { return 64, 64 }

// Main runs a package's tests inside a game loop, which Ebitengine
// requires before pixels can be read. Its window is invisible and never
// takes focus.
func Main(m *testing.M) {
	ebiten.SetWindowSize(64, 64)
	ebiten.SetWindowDecorated(false)
	ebiten.SetWindowMousePassthrough(true)
	g := &game{m: m, code: 1}
	if err := ebiten.RunGameWithOptions(g, &ebiten.RunGameOptions{
		InitUnfocused:     true,
		ScreenTransparent: true,
		SkipTaskbar:       true,
	}); err != nil {
		panic(err)
	}
	os.Exit(g.code)
}

// Pixels reads img back, premultiplied as it is on the GPU.
func Pixels(img *ebiten.Image) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, img.Bounds().Dx(), img.Bounds().Dy()))
	img.ReadPixels(out.Pix)
	return out
}

func WritePNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
