package render

import (
	"math"
	"testing"
)

func TestTrailShaderCompiles(t *testing.T) {
	if _, err := trailShader(); err != nil {
		t.Fatal(err)
	}
}

func TestTrailHull(t *testing.T) {
	inside := func(e []float32, x, y float64) float64 {
		d := math.Inf(1)
		for i := range 4 {
			d = min(d, float64(e[i*3])*x+float64(e[i*3+1])*y+float64(e[i*3+2]))
		}
		return d
	}
	for _, tt := range []struct {
		name    string
		corners [4][2]float64
		n       int
	}{
		{"clockwise", [4][2]float64{{10, 0}, {10, 10}, {0, 10}, {0, 0}}, 4},
		{"counterclockwise", [4][2]float64{{10, 0}, {0, 0}, {0, 10}, {10, 10}}, 4},
		{"bow tie", [4][2]float64{{10, 0}, {0, 10}, {10, 10}, {0, 0}}, 4},
		{"arrowhead", [4][2]float64{{0, 0}, {10, 0}, {0, 10}, {3, 3}}, 3},
		{"two corners met", [4][2]float64{{0, 0}, {10, 0}, {10, 0}, {0, 10}}, 3},
		{"line", [4][2]float64{{0, 0}, {5, 5}, {10, 10}, {2, 2}}, 2},
		{"point", [4][2]float64{{4, 4}, {4, 4}, {4, 4}, {4, 4}}, 2},
	} {
		hull, n := convexHull(tt.corners)
		if n != tt.n {
			t.Errorf("%s: %d hull corners %v, want %d", tt.name, n, hull[:n], tt.n)
			continue
		}
		e := hullEdges(hull, n, 0, 0)
		var cx, cy float64
		for _, p := range tt.corners {
			cx, cy = cx+p[0]/4, cy+p[1]/4
			if inside(e, p[0], p[1]) < -1e-6 {
				t.Errorf("%s: corner %v outside its hull", tt.name, p)
			}
		}
		if d := inside(e, cx, cy); n > 2 && d <= 0 {
			t.Errorf("%s: center is %v inside", tt.name, d)
		}
		if n > 2 && inside(e, 20, 5) > 0 {
			t.Errorf("%s: a far point is inside", tt.name)
		}
	}
}
