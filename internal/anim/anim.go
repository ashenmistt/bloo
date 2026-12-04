// Package anim implements Glide's animation primitives: a cubic bezier
// solver (the same model Hyprland and CSS use), a damped-spring
// alternative, and an AnimatedValue that can be retargeted mid-flight
// without jumping. It knows nothing about panes, layout or rendering.
package anim

import "math"

// Bezier is a cubic bezier easing curve with endpoints fixed at (0,0) and
// (1,1), parameterized by its two control points (X1,Y1) and (X2,Y2).
// Y1/Y2 may lie outside [0,1], which produces overshoot.
type Bezier struct {
	X1, Y1, X2, Y2 float64
}

func bezierCoord(s, p1, p2 float64) float64 {
	u := 1 - s
	return 3*u*u*s*p1 + 3*u*s*s*p2 + s*s*s
}

func bezierDerivative(s, p1, p2 float64) float64 {
	u := 1 - s
	return 3*u*u*p1 + 6*u*s*(p2-p1) + 3*s*s*(1-p2)
}

// bisectSolveX finds s such that bezierCoord(s, x1, x2) == t, by binary
// search. X control points for a valid easing curve keep x(s) monotonic
// over [0,1], which is what makes bisection valid here.
func bisectSolveX(x1, x2, t float64) float64 {
	lo, hi := 0.0, 1.0
	for range 30 {
		mid := (lo + hi) / 2
		if bezierCoord(mid, x1, x2) < t {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

// solveS finds s such that x(s) == t, preferring a few Newton iterations
// and falling back to bisection if Newton fails to converge or steps
// outside [0,1].
func solveS(x1, x2, t float64) float64 {
	s := t
	for range 8 {
		x := bezierCoord(s, x1, x2) - t
		d := bezierDerivative(s, x1, x2)
		if math.Abs(d) < 1e-6 {
			break
		}
		next := s - x/d
		if next < 0 || next > 1 || math.IsNaN(next) {
			break
		}
		s = next
		if math.Abs(x) < 1e-7 {
			return s
		}
	}
	if math.Abs(bezierCoord(s, x1, x2)-t) > 1e-5 {
		return bisectSolveX(x1, x2, t)
	}
	return s
}

// Value returns y for progress t in [0,1]. t outside [0,1] is clamped at
// the endpoints (0 and 1 respectively).
func (b Bezier) Value(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	s := solveS(b.X1, b.X2, t)
	return bezierCoord(s, b.Y1, b.Y2)
}

// Named default curves, matching the spec's config examples.
var (
	Snappy = Bezier{0.23, 1.0, 0.32, 1.0} // ease-out quint
	Bouncy = Bezier{0.05, 0.9, 0.1, 1.05} // slight overshoot
	Linear = Bezier{0, 0, 1, 1}
)

// Spring is a damped harmonic oscillator used as an alternative to
// bezier+duration easing. Mass defaults to 1 if zero.
type Spring struct {
	Stiffness float64
	Damping   float64
	Mass      float64
}

// Step advances one semi-implicit Euler integration step and returns the
// new value and velocity.
func (s Spring) Step(value, velocity, target, dt float64) (newValue, newVelocity float64) {
	mass := s.Mass
	if mass <= 0 {
		mass = 1
	}
	accel := (-s.Stiffness*(value-target) - s.Damping*velocity) / mass
	newVelocity = velocity + accel*dt
	newValue = value + newVelocity*dt
	return
}

// restVelocityEps/restValueEps decide when a spring is considered settled.
const (
	restVelocityEps = 1e-3
	restValueEps    = 1e-3
)

type Mode int

const (
	ModeBezier Mode = iota
	ModeSpring
)

// AnimatedValue holds one animated scalar (one component of a pane's
// rect, opacity, scale, etc). Retargeting mid-flight starts the new leg
// from the value's current position, never from where the previous
// animation started, so interrupting a move never jumps.
type AnimatedValue struct {
	mode     Mode
	curve    Bezier
	duration float64 // seconds; bezier mode only
	spring   Spring  // spring mode only

	start, target, current float64
	velocity               float64 // spring mode only
	elapsed                float64 // bezier mode only
	done                   bool
}

// NewBezier creates an AnimatedValue at rest at initial, using bezier+
// duration easing.
func NewBezier(initial float64, curve Bezier, durationSeconds float64) *AnimatedValue {
	return &AnimatedValue{
		mode:     ModeBezier,
		curve:    curve,
		duration: durationSeconds,
		start:    initial,
		target:   initial,
		current:  initial,
		done:     true,
	}
}

// NewSpring creates an AnimatedValue at rest at initial, using spring
// physics instead of bezier+duration.
func NewSpring(initial float64, spring Spring) *AnimatedValue {
	return &AnimatedValue{
		mode:    ModeSpring,
		spring:  spring,
		start:   initial,
		target:  initial,
		current: initial,
		done:    true,
	}
}

// SetTarget retargets the animation. For bezier mode this restarts the
// easing from the value's current live position over the full configured
// duration. For spring mode the velocity is left untouched, so the spring
// retargets naturally without any discontinuity.
func (a *AnimatedValue) SetTarget(target float64) {
	if target == a.target {
		return
	}
	a.target = target
	switch a.mode {
	case ModeBezier:
		a.start = a.current
		a.elapsed = 0
	case ModeSpring:
		// Nothing else to do: velocity carries over.
	}
	a.done = false
}

// Advance steps the animation forward by dt seconds.
func (a *AnimatedValue) Advance(dt float64) {
	if a.done {
		return
	}
	switch a.mode {
	case ModeBezier:
		a.elapsed += dt
		if a.duration <= 0 || a.elapsed >= a.duration {
			a.current = a.target
			a.done = true
			return
		}
		t := a.elapsed / a.duration
		p := a.curve.Value(t)
		a.current = a.start + (a.target-a.start)*p
	case ModeSpring:
		a.current, a.velocity = a.spring.Step(a.current, a.velocity, a.target, dt)
		if math.Abs(a.current-a.target) < restValueEps && math.Abs(a.velocity) < restVelocityEps {
			a.current = a.target
			a.velocity = 0
			a.done = true
		}
	}
}

// Reconfigure switches this value to bezier+duration easing for its
// *next* SetTarget call, without touching its current value. Panes
// reuse one persistent AnimatedValue per property (X, Y, W, H, ...)
// across many different events (open, swap, resize, ...), each with
// its own configured curve/duration, so the curve must be switchable
// independently of retargeting.
func (a *AnimatedValue) Reconfigure(curve Bezier, durationSeconds float64) {
	a.mode = ModeBezier
	a.curve = curve
	a.duration = durationSeconds
}

// ReconfigureSpring switches this value to spring easing for its next
// SetTarget call. See Reconfigure.
func (a *AnimatedValue) ReconfigureSpring(spring Spring) {
	a.mode = ModeSpring
	a.spring = spring
}

func (a *AnimatedValue) Value() float64  { return a.current }
func (a *AnimatedValue) Target() float64 { return a.target }
func (a *AnimatedValue) Done() bool      { return a.done }

// Jump immediately sets both current and target, cancelling any
// in-flight animation. Used e.g. for live window-resize, which the spec
// says never animates.
func (a *AnimatedValue) Jump(value float64) {
	a.start = value
	a.target = value
	a.current = value
	a.velocity = 0
	a.elapsed = 0
	a.done = true
}
