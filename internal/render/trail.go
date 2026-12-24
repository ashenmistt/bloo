package render

import (
	"image/color"
	"math"
	"sync"

	"github.com/hajimehoshi/ebiten/v2"
)

// Each edge is (nx, ny, c): dot(edge, (p, 1)) is p's distance inside it.
// Summing the per-edge coverage losses, rather than taking their minimum,
// lets a sliver thinner than a pixel fade out instead of turning blotchy.
const trailShaderSrc = `
//kage:unit pixels
package main

var Origin vec2
var Edges [4]vec3
var MaskMin vec2
var MaskMax vec2

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	p := dstPos.xy - imageDstOrigin() - Origin
	coverage := 1.0
	for i := 0; i < 4; i++ {
		coverage += clamp(dot(Edges[i], vec3(p, 1))+0.5, 0, 1) - 1
	}
	m := clamp(p-MaskMin+0.5, 0, 1) * clamp(MaskMax-p+0.5, 0, 1)
	return color * max(coverage, 0) * (1 - m.x*m.y)
}
`

// trailShader is compiled on first use, by the first cursor drawn.
var trailShader = sync.OnceValues(func() (*ebiten.Shader, error) {
	return ebiten.NewShader([]byte(trailShaderSrc))
})

// TrailDraw is one frame of the cursor trail, in destination pixels.
type TrailDraw struct {
	Corners [4][2]float64 // in any order; their convex hull is filled
	Color   color.Color
	Opacity float64
	// Mask (x0, y0, x1, y1) is cut out of the trail. Zero cuts nothing.
	Mask [4]float64
}

// DrawTrail fills the hull of the trail's corners with antialiased edges.
func DrawTrail(dst *ebiten.Image, t TrailDraw) {
	shader, err := trailShader()
	if err != nil {
		return
	}
	hull, n := convexHull(t.Corners)
	if n < 3 {
		return // no area
	}

	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, p := range hull[:n] {
		minX, maxX = min(minX, p[0]), max(maxX, p[0])
		minY, maxY = min(minY, p[1]), max(maxY, p[1])
	}
	b := dst.Bounds()
	x0 := max(math.Floor(minX)-1, float64(b.Min.X))
	y0 := max(math.Floor(minY)-1, float64(b.Min.Y))
	x1 := min(math.Ceil(maxX)+1, float64(b.Max.X))
	y1 := min(math.Ceil(maxY)+1, float64(b.Max.Y))
	if !(x0 < x1 && y0 < y1) {
		return
	}

	cr, cg, cb, ca := t.Color.RGBA()
	o := float32(t.Opacity) / 0xffff
	r, g, bl, a := float32(cr)*o, float32(cg)*o, float32(cb)*o, float32(ca)*o
	vertex := func(x, y float64) ebiten.Vertex {
		return ebiten.Vertex{DstX: float32(x), DstY: float32(y), ColorR: r, ColorG: g, ColorB: bl, ColorA: a}
	}
	vertices := [4]ebiten.Vertex{vertex(x0, y0), vertex(x1, y0), vertex(x0, y1), vertex(x1, y1)}
	indices := [6]uint16{0, 1, 2, 1, 3, 2}

	opts := &ebiten.DrawTrianglesShaderOptions{}
	opts.Uniforms = map[string]any{
		// Relative to the quad, so float32 stays precise on big screens.
		"Origin":  [2]float32{float32(x0), float32(y0)},
		"Edges":   hullEdges(hull, n, x0, y0),
		"MaskMin": [2]float32{float32(t.Mask[0] - x0), float32(t.Mask[1] - y0)},
		"MaskMax": [2]float32{float32(t.Mask[2] - x0), float32(t.Mask[3] - y0)},
	}
	dst.DrawTrianglesShader(vertices[:], indices[:], shader, opts)
}

// hullEdges returns the hull's inward half-planes as (nx, ny, c) triples
// relative to (ox, oy). Unused slots contain every point.
func hullEdges(hull [4][2]float64, n int, ox, oy float64) []float32 {
	edges := make([]float32, 12)
	for i := range 4 {
		edges[i*3+2] = 1
		if i >= n {
			continue
		}
		p, q := hull[i], hull[(i+1)%n]
		dx, dy := q[0]-p[0], q[1]-p[1]
		l := math.Hypot(dx, dy)
		if l == 0 {
			continue
		}
		nx, ny := -dy/l, dx/l
		edges[i*3] = float32(nx)
		edges[i*3+1] = float32(ny)
		edges[i*3+2] = float32(-nx*(p[0]-ox) - ny*(p[1]-oy))
	}
	return edges
}

// convexHull orders the corners so that the inside is always on the same
// side of every edge, dropping any that fall inside the others. Corners
// that overtake each other would otherwise fold the quad into a bow tie.
func convexHull(pts [4][2]float64) (hull [4][2]float64, n int) {
	for i := 1; i < len(pts); i++ {
		for j := i; j > 0; j-- {
			a, b := pts[j-1], pts[j]
			if a[0] < b[0] || a[0] == b[0] && a[1] <= b[1] {
				break
			}
			pts[j-1], pts[j] = b, a
		}
	}
	cross := func(o, a, b [2]float64) float64 {
		return (a[0]-o[0])*(b[1]-o[1]) - (a[1]-o[1])*(b[0]-o[0])
	}
	var chain [9][2]float64
	k := 0
	add := func(p [2]float64, floor int) {
		for k >= floor+2 && cross(chain[k-2], chain[k-1], p) <= 0 {
			k--
		}
		chain[k] = p
		k++
	}
	for _, p := range pts {
		add(p, 0)
	}
	k-- // the last point starts the way back
	for i, floor := len(pts)-1, k; i >= 0; i-- {
		add(pts[i], floor)
	}
	n = min(k-1, 4) // the first point is repeated at the end
	copy(hull[:], chain[:n])
	return hull, n
}
