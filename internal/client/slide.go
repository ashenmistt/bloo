package client

import (
	"math"

	"bloo/internal/anim"
	"bloo/internal/config"
)

// wsTransition is a workspace slide in progress. Workspaces sit side by
// side on a strip, one window width apart, and a single animated camera
// moves along it. Switching again mid-slide only gives the camera a new
// target, so the picture never jumps, however the switches are chained.
//
// The camera is always between two neighbouring slots, so at most two
// workspaces are visible; from/to/progress/direction describe that pair.
type wsTransition struct {
	from, to  int
	progress  float64 // 0 -> 1
	direction float64 // +1 if to is on the right of from, else -1

	slots  map[int]int // strip slot -> workspace
	lo, hi int         // occupied slots, contiguous
	camera *anim.AnimatedValue
}

func newSlide(from int, rest float64) *wsTransition {
	return &wsTransition{
		slots:  map[int]int{0: from},
		camera: anim.NewBezier(0, anim.Linear, 0).Rest(rest),
	}
}

// slotFor finds ws on the strip, extending it at the end that direction
// points to if it isn't there yet.
func (t *wsTransition) slotFor(ws int, direction float64) int {
	for slot, w := range t.slots {
		if w == ws {
			return slot
		}
	}
	slot := t.hi + 1
	if direction < 0 {
		slot = t.lo - 1
	}
	t.slots[slot] = ws
	t.lo, t.hi = min(t.lo, slot), max(t.hi, slot)
	return slot
}

// sync derives the visible pair from the camera.
func (t *wsTransition) sync() {
	pos := min(max(t.camera.Value(), float64(t.lo)), float64(t.hi))
	left := min(int(math.Floor(pos)), t.hi-1)
	f := pos - float64(left)
	if t.camera.Target() >= pos {
		t.from, t.to, t.progress, t.direction = t.slots[left], t.slots[left+1], f, 1
	} else {
		t.from, t.to, t.progress, t.direction = t.slots[left+1], t.slots[left], 1-f, -1
	}
}

// workspaceOffset is how far the running slide displaces ws.
func (c *Client) workspaceOffset(ws int) float64 {
	t := c.transition
	if t == nil {
		return 0
	}
	switch ws {
	case t.from:
		return -t.progress * c.winW * t.direction
	case t.to:
		return (1 - t.progress) * c.winW * t.direction
	}
	return 0
}

func (c *Client) slideTo(n int) {
	if !c.cfg.Animation.Enabled {
		c.transition = nil
		return
	}
	t := c.transition
	if t == nil {
		t = newSlide(c.currentWorkspace, 0.5/max(c.winW, 1))
		c.transition = t
	}
	direction := 1.0
	if n < c.currentWorkspace {
		direction = -1
	}
	spec := c.cfg.Resolve(config.EventWorkspace)
	if spec.UseSpring {
		// Overshooting would push the arriving panes past the window edge
		// and clip them there, so a slide is at least critically damped.
		spec.Spring.Damping = max(spec.Spring.Damping, 2*math.Sqrt(spec.Spring.Stiffness))
	}
	c.retarget(t.camera, spec, float64(t.slotFor(n, direction)))
	t.sync()
}

func (c *Client) advanceSlide(dt float64) {
	if c.transition == nil {
		return
	}
	c.transition.camera.Advance(dt)
	if c.transition.camera.Done() {
		c.transition = nil
		return
	}
	c.transition.sync()
}
