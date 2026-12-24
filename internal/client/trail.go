package client

import "math"

type point struct{ x, y float64 }

type rectangle struct{ x0, y0, x1, y1 float64 }

func (r rectangle) corners() [4]point {
	return [4]point{{r.x1, r.y0}, {r.x1, r.y1}, {r.x0, r.y1}, {r.x0, r.y0}}
}

// paneTransform maps pane-local pixels to the screen.
type paneTransform struct {
	origin point
	scale  float64
}

func (t paneTransform) screen(p point) point {
	return point{t.origin.x + p.x*t.scale, t.origin.y + p.y*t.scale}
}

func (t paneTransform) local(p point) point {
	return point{(p.x - t.origin.x) / t.scale, (p.y - t.origin.y) / t.scale}
}

const (
	// trailFirstStep caps the step that starts a trail: after an idle gap
	// dt says nothing about when the cursor moved.
	trailFirstStep = 1.0 / 120
	// trailSettle is how long after a grid resize cursor moves are taken
	// for the program's redraw, not for jumps worth a trail.
	trailSettle = 0.15
	// trailDone is the distance in pixels at which a corner has arrived.
	trailDone = 0.5
)

type trailConfig struct {
	rest       float64 // seconds the cursor must stay put to be followed
	fast, slow float64 // seconds to close to 1/1024 of the distance
	threshold  float64 // cells
}

// trailInput describes the focused pane's cursor in the current frame.
type trailInput struct {
	pane         uint32
	at           paneTransform
	cursor       rectangle // pane-local pixels
	hidden       bool
	cols, rows   int
	cellW, cellH float64
}

// cursorTrail is modelled on kitty's cursor trail: four corners that ease
// towards the cursor's corners independently, the leading ones faster.
// They are kept in the followed pane's local pixels, which is what makes
// them move, scale and slide along with it.
type cursorTrail struct {
	last    trailInput // last frame's; pane 0 before the first one
	target  rectangle
	corners [4]point // order of rectangle.corners
	rested  float64  // seconds since the cursor last moved
	settle  float64  // seconds left in which moves start no trail
	opacity float64
	running bool
}

// update advances the trail by dt seconds and reports whether it needs
// another frame.
func (t *cursorTrail) update(dt float64, cfg trailConfig, in trailInput) bool {
	prev := t.last
	t.last = in
	if prev.pane == 0 || prev.cellW != in.cellW || prev.cellH != in.cellH {
		*t = cursorTrail{last: in, target: in.cursor, corners: in.cursor.corners(), rested: cfg.rest, settle: trailSettle}
		return true
	}

	wasRunning := t.running
	t.settle = max(t.settle-dt, 0)
	jumped := in.pane != prev.pane
	switch {
	case jumped:
		for i, c := range t.corners {
			t.corners[i] = in.at.local(prev.at.screen(c))
		}
		t.rested, t.settle = cfg.rest, 0
	case in.cursor != prev.cursor:
		t.rested = 0
	default:
		t.rested += dt
	}
	if !jumped && (in.cols != prev.cols || in.rows != prev.rows) {
		t.settle = trailSettle
	}
	if t.rested >= cfg.rest {
		t.target = in.cursor
	}

	switch {
	case !wasRunning && !in.hidden:
		t.opacity = 1
	case !wasRunning && jumped:
		t.opacity = 0
	case in.hidden:
		t.opacity = max(t.opacity-dt/cfg.slow, 0)
	default:
		t.opacity = min(t.opacity+dt/cfg.slow, 1)
	}

	switch {
	case in.hidden && t.opacity == 0:
		t.arrive()
	case jumped || wasRunning:
		t.advance(dt, wasRunning, cfg)
	case t.settle > 0 || t.near(in, cfg.threshold):
		t.arrive()
	case in.hidden:
		// Programs hide the cursor to redraw. Hold on to where it was
		// last seen, so a trail can start from there once it shows.
	default:
		t.advance(dt, wasRunning, cfg)
	}

	pending := !in.hidden && t.rested < cfg.rest
	// One frame more than it runs, to clear the last one drawn.
	return t.running || wasRunning || pending || t.settle > 0
}

func (t *cursorTrail) arrive() {
	t.corners = t.target.corners()
	t.running = false
}

// near reports whether the target is within the threshold on both axes.
func (t *cursorTrail) near(in trailInput, threshold float64) bool {
	c, to := t.corners[0], t.target.corners()[0]
	return math.Abs(math.Round((to.x-c.x)/in.cellW)) <= threshold &&
		math.Abs(math.Round((to.y-c.y)/in.cellH)) <= threshold
}

func (t *cursorTrail) advance(dt float64, wasRunning bool, cfg trailConfig) {
	if !wasRunning {
		dt = min(dt, trailFirstStep)
	}
	targets := t.target.corners()
	center := point{(t.target.x0 + t.target.x1) / 2, (t.target.y0 + t.target.y1) / 2}

	// lead is the cosine between a corner's way to its target and its
	// outward direction: highest for the corners at the front of the move.
	var lead [4]float64
	lo, hi := math.Inf(1), math.Inf(-1)
	for i, to := range targets {
		dx, dy := to.x-t.corners[i].x, to.y-t.corners[i].y
		ox, oy := to.x-center.x, to.y-center.y
		if l := math.Hypot(dx, dy) * math.Hypot(ox, oy); l > 1e-9 {
			lead[i] = (dx*ox + dy*oy) / l
		}
		lo, hi = min(lo, lead[i]), max(hi, lead[i])
	}

	t.running = false
	for i, to := range targets {
		decay := cfg.slow
		if hi > lo {
			decay += (cfg.fast - cfg.slow) * (lead[i] - lo) / (hi - lo)
		}
		left := math.Exp2(-10 * dt / decay)
		c := &t.corners[i]
		c.x = to.x + (c.x-to.x)*left
		c.y = to.y + (c.y-to.y)*left
		if math.Abs(c.x-to.x) >= trailDone || math.Abs(c.y-to.y) >= trailDone {
			t.running = true
		}
	}
	if !t.running {
		t.arrive()
	}
}
