package client

import (
	"math"
	"testing"
)

const frame = 1.0 / 120

var trailCfg = trailConfig{rest: 0.003, fast: 0.1, slow: 0.4, threshold: 2}

// at returns a 10x20 block cursor in an unscaled pane at the screen origin.
func at(pane uint32, col, row float64) trailInput {
	return trailInput{
		pane: pane, at: paneTransform{scale: 1},
		cursor: rectangle{col * 10, row * 20, col*10 + 10, row*20 + 20},
		cols:   80, rows: 24, cellW: 10, cellH: 20,
	}
}

// settledTrail is a trail at rest on in.
func settledTrail(t *testing.T, in trailInput) *cursorTrail {
	t.Helper()
	tr := &cursorTrail{}
	run(t, tr, in, frame)
	if tr.running {
		t.Fatal("trail running on the first cursor ever seen")
	}
	return tr
}

// run updates until the trail goes idle and returns the number of updates.
func run(t *testing.T, tr *cursorTrail, in trailInput, dt float64) int {
	t.Helper()
	for n := 1; n <= 10000; n++ {
		if !tr.update(dt, trailCfg, in) {
			if tr.running {
				t.Fatal("idle while running")
			}
			return n
		}
	}
	t.Fatal("trail never went idle")
	return 0
}

func checkCorners(t *testing.T, got, want [4]point, tolerance float64) {
	t.Helper()
	for i := range got {
		if math.Hypot(got[i].x-want[i].x, got[i].y-want[i].y) > tolerance {
			t.Fatalf("corners = %.6f, want %.6f", got, want)
		}
	}
}

// The expected positions come from a separate model of the formula.
func TestTrailPositions(t *testing.T) {
	tests := []struct {
		name     string
		from, to trailInput
		after    map[int][4]point
	}{
		{"horizontal", at(1, 0, 0), at(1, 40, 0), map[int][4]point{
			1:  {{185.507590, 0}, {185.507590, 20}, {53.785376, 20}, {53.785376, 0}},
			2:  {{284.007895, 0}, {284.007895, 20}, {100.338585, 20}, {100.338585, 0}},
			12: {{409.609375, 0}, {409.609375, 20}, {329.289322, 20}, {329.289322, 0}},
		}},
		{"diagonal", at(1, 0, 0), at(1, 40, 10), map[int][4]point{
			1:  {{92.519790, 41.259895}, {185.507590, 107.753795}, {82.519790, 61.259895}, {53.785376, 26.892688}},
			2:  {{158.015790, 74.007895}, {284.007895, 157.003948}, {148.015790, 94.007895}, {100.338585, 50.169292}},
			12: {{385, 187.5}, {409.609375, 219.804688}, {375, 207.5}, {329.289322, 164.644661}},
		}},
		{"up-left", at(1, 40, 10), at(1, 0, 0), map[int][4]point{
			1:  {{327.480210, 158.740105}, {356.214624, 193.107312}, {317.480210, 178.740105}, {224.492410, 112.246205}},
			12: {{35, 12.5}, {80.710678, 55.355339}, {25, 32.5}, {0.390625, 0.195312}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := settledTrail(t, tt.from)
			tr.update(frame, trailCfg, tt.to) // sees the move, but it has not rested yet
			checkCorners(t, tr.corners, tt.from.cursor.corners(), 0)
			for n := 1; n <= 47; n++ {
				if !tr.update(frame, trailCfg, tt.to) {
					t.Fatalf("idle at step %d", n)
				}
				if want, ok := tt.after[n]; ok {
					checkCorners(t, tr.corners, want, 1e-5)
				}
				if tr.running != (n < 47) {
					t.Fatalf("running = %v at step %d", tr.running, n)
				}
			}
			checkCorners(t, tr.corners, tt.to.cursor.corners(), 0)
			if tr.update(frame, trailCfg, tt.to) {
				t.Fatal("still animating after the clearing frame")
			}
		})
	}
}

func TestTrailFrameRateIndependent(t *testing.T) {
	for _, to := range []trailInput{at(1, 60, 0), at(1, 60, 20)} {
		sample := func(hz int) [4]point {
			tr := settledTrail(t, at(1, 0, 0))
			tr.update(frame, trailCfg, to)
			tr.update(frame, trailCfg, to) // the first step is capped
			for range hz / 20 {
				tr.update(1/float64(hz), trailCfg, to)
			}
			return tr.corners
		}
		want := sample(960)
		for _, hz := range []int{60, 120, 240} {
			checkCorners(t, sample(hz), want, 3)
		}
	}
}

func TestTrailThreshold(t *testing.T) {
	for _, tt := range []struct {
		col, row float64
		want     bool
	}{
		{11, 5, false}, {12, 5, false}, {12, 7, false}, {8, 3, false},
		{13, 5, true}, {7, 5, true}, {10, 8, true}, {13, 6, true},
	} {
		tr := settledTrail(t, at(1, 10, 5))
		tr.update(frame, trailCfg, at(1, tt.col, tt.row))
		tr.update(frame, trailCfg, at(1, tt.col, tt.row))
		if tr.running != tt.want {
			t.Errorf("move to %v,%v: running = %v", tt.col, tt.row, tr.running)
		}
	}

	// Typing never shows one, however far it gets.
	tr := settledTrail(t, at(1, 0, 0))
	for col := range 70 {
		for range 3 {
			tr.update(frame, trailCfg, at(1, float64(col), 0))
			if tr.running {
				t.Fatalf("trail while typing column %d", col)
			}
		}
	}

	// A running trail follows small moves too.
	tr = settledTrail(t, at(1, 0, 0))
	tr.update(frame, trailCfg, at(1, 40, 0))
	tr.update(frame, trailCfg, at(1, 40, 0))
	tr.update(frame, trailCfg, at(1, 41, 0))
	tr.update(frame, trailCfg, at(1, 41, 0))
	if !tr.running || tr.target != at(1, 41, 0).cursor {
		t.Fatalf("running = %v, target %v", tr.running, tr.target)
	}
}

func TestTrailWaitsForRest(t *testing.T) {
	home := at(1, 0, 0)
	tr := settledTrail(t, home)
	for i := range 20 {
		if !tr.update(0.002, trailCfg, at(1, float64(20+i%2*20), 0)) {
			t.Fatal("must ask for a frame to find out whether the cursor rests")
		}
		checkCorners(t, tr.corners, home.cursor.corners(), 0)
	}
	// Two 2ms frames in place make more than 3ms.
	last := at(1, 40, 0)
	tr.update(0.002, trailCfg, last)
	if tr.running {
		t.Fatal("trail started after 2ms")
	}
	tr.update(0.002, trailCfg, last)
	if !tr.running {
		t.Fatal("trail did not start after 4ms")
	}

	// Away and back again within the rest time is no move at all.
	tr = settledTrail(t, home)
	tr.update(frame, trailCfg, at(1, 40, 0))
	run(t, tr, home, frame)
	checkCorners(t, tr.corners, home.cursor.corners(), 0)
}

func TestTrailPaneChange(t *testing.T) {
	from, to := at(1, 5, 5), at(2, 5, 5)
	to.at.origin = point{30, 0} // 3 cells away, and in the same cell
	tr := settledTrail(t, from)

	// Starts at once, by one frame's step even after an idle gap.
	tr.update(0.05, trailCfg, to)
	if !tr.running || tr.opacity != 1 {
		t.Fatalf("running = %v, opacity %v", tr.running, tr.opacity)
	}
	back := to.at.screen(tr.corners[3])
	want := 50 + 30*(1-math.Exp2(-10*frame/0.4))
	if math.Abs(back.x-want) > 1e-9 || back.y != 100 {
		t.Fatalf("trailing corner = %v, want x %v", back, want)
	}
	run(t, tr, to, frame)
	checkCorners(t, tr.corners, to.cursor.corners(), 0)

	// Even a move below the threshold trails across panes.
	near := at(3, 5, 5)
	near.at.origin = point{40, 0}
	if tr.update(frame, trailCfg, near); !tr.running {
		t.Fatal("no trail for a short hop between panes")
	}
}

func TestTrailHidden(t *testing.T) {
	tr := settledTrail(t, at(1, 0, 0))
	to := at(1, 70, 20)
	tr.update(frame, trailCfg, to)
	tr.update(frame, trailCfg, to)
	to.hidden = true
	tr.update(0.1, trailCfg, to)
	if math.Abs(tr.opacity-0.75) > 1e-9 || !tr.running {
		t.Fatalf("opacity = %v, running = %v", tr.opacity, tr.running)
	}
	run(t, tr, to, frame)

	// Hidden at rest: no trail and no frames, wherever it goes.
	for _, col := range []float64{0, 60, 5} {
		in := at(1, col, 0)
		in.hidden = true
		for range 3 {
			if tr.update(frame, trailCfg, in) || tr.running {
				t.Fatal("a hidden cursor asked for frames")
			}
		}
	}

	// Focusing a pane whose cursor is hidden shows nothing.
	tr = settledTrail(t, at(1, 0, 0))
	in := at(2, 60, 0)
	in.hidden = true
	if tr.update(frame, trailCfg, in) || tr.running {
		t.Fatal("trail towards a hidden cursor")
	}
}

func TestTrailSurvivesHiddenRedraw(t *testing.T) {
	home := at(1, 0, 0)
	tr := settledTrail(t, home)
	for _, col := range []float64{0, 30, 50} {
		in := at(1, col, 10)
		in.hidden = true
		tr.update(frame, trailCfg, in)
		tr.update(frame, trailCfg, in)
	}
	checkCorners(t, tr.corners, home.cursor.corners(), 0)
	tr.update(frame, trailCfg, at(1, 40, 0))
	tr.update(frame, trailCfg, at(1, 40, 0))
	if !tr.running || tr.opacity != 1 {
		t.Fatalf("running = %v, opacity = %v", tr.running, tr.opacity)
	}
}

func TestTrailCarriedByPane(t *testing.T) {
	in := at(1, 10, 5)
	tr := settledTrail(t, in)
	for i := range 40 {
		in.at.origin.x += 25
		in.at.origin.y -= 7
		in.at.scale = 0.87 + float64(i)/300
		if tr.update(frame, trailCfg, in) {
			t.Fatal("pane motion started a trail")
		}
		checkCorners(t, tr.corners, in.cursor.corners(), 0)
	}

	// A trail in flight looks the same from inside a pane that moves.
	still, moving := settledTrail(t, at(1, 0, 0)), settledTrail(t, at(1, 0, 0))
	a, b := at(1, 40, 10), at(1, 40, 10)
	for range 20 {
		b.at.origin.x += 30
		still.update(frame, trailCfg, a)
		moving.update(frame, trailCfg, b)
		checkCorners(t, moving.corners, still.corners, 0)
	}
}

func TestTrailIgnoresReflow(t *testing.T) {
	in := at(1, 60, 5)
	tr := settledTrail(t, in)
	in = at(1, 10, 9)
	in.cols, in.rows = 40, 24
	for range 5 {
		tr.update(frame, trailCfg, in)
		if tr.running {
			t.Fatal("trail from the reflow")
		}
	}
	// The shell redrawing its prompt right after.
	in.cursor = at(1, 30, 2).cursor
	for range 5 {
		tr.update(frame, trailCfg, in)
		if tr.running {
			t.Fatal("trail from the redraw")
		}
	}
	run(t, tr, in, frame)

	in.cursor = at(1, 0, 20).cursor
	tr.update(frame, trailCfg, in)
	tr.update(frame, trailCfg, in)
	if !tr.running {
		t.Fatal("no trail once the pane has settled")
	}

	// A new cell size leaves nothing to compare with.
	in.cellW, in.cellH = 20, 40
	tr.update(frame, trailCfg, in)
	if tr.running {
		t.Fatal("trail across a rescale")
	}
}
