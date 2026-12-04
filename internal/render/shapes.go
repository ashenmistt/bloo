// Package render holds Glide's GPU-facing pieces: shape helpers, the
// glyph atlas, and the pane compositor. It is the only package that
// touches Ebitengine directly outside of cmd/glide's window glue.
package render

import "github.com/hajimehoshi/ebiten/v2/vector"

// RoundedRectPath builds a closed path for a rectangle with rounded
// corners, via four quarter-circle ArcTo calls (the same technique as
// HTML canvas's roundRect).
func RoundedRectPath(x, y, w, h, radius float32) *vector.Path {
	if radius > w/2 {
		radius = w / 2
	}
	if radius > h/2 {
		radius = h / 2
	}
	if radius < 0 {
		radius = 0
	}

	p := &vector.Path{}
	p.MoveTo(x+radius, y)
	p.LineTo(x+w-radius, y)
	p.ArcTo(x+w, y, x+w, y+radius, radius)
	p.LineTo(x+w, y+h-radius)
	p.ArcTo(x+w, y+h, x+w-radius, y+h, radius)
	p.LineTo(x+radius, y+h)
	p.ArcTo(x, y+h, x, y+h-radius, radius)
	p.LineTo(x, y+radius)
	p.ArcTo(x, y, x+radius, y, radius)
	p.Close()
	return p
}
