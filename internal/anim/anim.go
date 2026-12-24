// Package anim implements Bloo's animation primitives: a cubic bezier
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

// slope returns dy/dt at progress t.
func (b Bezier) slope(t float64) float64 {
	const h = 1e-3
	lo, hi := max(t-h, 0), min(t+h, 1)
	return (b.Value(hi) - b.Value(lo)) / (hi - lo)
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

// params returns the oscillator's natural frequency and decay rate.
func (s Spring) params() (omega0, gamma float64) {
	mass := s.Mass
	if mass <= 0 {
		mass = 1
	}
	return math.Sqrt(max(s.Stiffness, 1e-4) / mass), max(s.Damping, 0) / (2 * mass)
}

// Step moves the spring dt seconds along its exact solution (the same
// closed form as hyprutils' advanceSpring), so the curve does not depend
// on how dt is divided into frames.
func (s Spring) Step(value, velocity, target, dt float64) (newValue, newVelocity float64) {
	if dt <= 0 {
		return value, velocity
	}
	w0, g := s.params()
	x := value - target

	if math.Abs(g-w0) <= max(w0, 1)*1e-4 { // critically damped
		e := math.Exp(-g * dt)
		b := velocity + g*x
		return target + e*(x+b*dt), e * (velocity - g*b*dt)
	}
	if g < w0 {
		wd := math.Sqrt(w0*w0 - g*g)
		e := math.Exp(-g * dt)
		sin, cos := math.Sincos(wd * dt)
		return target + e*(x*cos+(velocity+g*x)/wd*sin),
			e * (velocity*cos - (g*velocity+w0*w0*x)/wd*sin)
	}
	root := math.Sqrt(g*g - w0*w0)
	r1, r2 := -g+root, -g-root
	a := (velocity - r2*x) / (r1 - r2)
	b := x - a
	e1, e2 := math.Exp(r1*dt), math.Exp(r2*dt)
	return target + a*e1 + b*e2, a*r1*e1 + b*r2*e2
}

const (
	defaultRest = 1e-3
	// maxSpringSeconds ends springs configured with next to no damping,
	// which would otherwise keep the app rendering forever.
	maxSpringSeconds = 10
	// retargetRamp is the fraction of a bezier leg over which the new
	// curve takes over from the velocity of the leg it interrupted.
	retargetRamp = 0.25
)

type Mode int

const (
	ModeBezier Mode = iota
	ModeSpring
)

type easing struct {
	mode     Mode
	curve    Bezier
	duration float64 // seconds; bezier mode only
	spring   Spring  // spring mode only
}

// AnimatedValue holds one animated scalar (one component of a pane's
// rect, opacity, scale, etc). Retargeting mid-flight starts the new leg
// from the value's current position and velocity, never from where the
// previous animation started, so interrupting a move never jumps.
type AnimatedValue struct {
	easing        // of the leg in flight
	next   easing // of the next leg, see Reconfigure

	start, target, current float64
	velocity               float64 // units per second
	carry                  float64 // bezier mode: velocity inherited from an interrupted leg
	elapsed                float64
	done                   bool

	rest   float64
	lo, hi float64
}

func newValue(initial float64, e easing) *AnimatedValue {
	return &AnimatedValue{
		easing: e, next: e,
		start: initial, target: initial, current: initial,
		done: true,
		rest: defaultRest,
		lo:   math.Inf(-1), hi: math.Inf(1),
	}
}

// NewBezier creates an AnimatedValue at rest at initial, using bezier+
// duration easing.
func NewBezier(initial float64, curve Bezier, durationSeconds float64) *AnimatedValue {
	return newValue(initial, easing{mode: ModeBezier, curve: curve, duration: durationSeconds})
}

// NewSpring creates an AnimatedValue at rest at initial, using spring
// physics instead of bezier+duration.
func NewSpring(initial float64, spring Spring) *AnimatedValue {
	return newValue(initial, easing{mode: ModeSpring, spring: spring})
}

// Rest sets how close to its target, in the value's own unit, a spring
// has to get before it stops. Pick the largest invisible difference: a
// spring's tail costs frames for as long as it lasts.
func (a *AnimatedValue) Rest(eps float64) *AnimatedValue {
	a.rest = eps
	return a
}

// Range bounds what Value reports, for properties like opacity where an
// overshooting curve would be meaningless.
func (a *AnimatedValue) Range(lo, hi float64) *AnimatedValue {
	a.lo, a.hi = lo, hi
	return a
}

// SetTarget retargets the animation from the value's current position,
// carrying its velocity into the new leg. Setting the target it already
// has leaves the leg in flight alone.
func (a *AnimatedValue) SetTarget(target float64) {
	if target == a.target {
		return
	}
	a.easing = a.next
	a.start = a.current
	a.target = target
	a.elapsed = 0
	a.carry = a.velocity
	a.done = false
}

// Advance steps the animation forward by dt seconds.
func (a *AnimatedValue) Advance(dt float64) {
	if a.done || dt <= 0 {
		return
	}
	a.elapsed += dt
	switch a.mode {
	case ModeBezier:
		if a.elapsed >= a.duration {
			a.settle()
			return
		}
		a.advanceBezier()
	case ModeSpring:
		a.current, a.velocity = a.spring.Step(a.current, a.velocity, a.target, dt)
		w0, _ := a.spring.params()
		atRest := math.Abs(a.current-a.target) < a.rest && math.Abs(a.velocity) < a.rest*w0
		if atRest || a.elapsed > maxSpringSeconds {
			a.settle()
		}
	}
}

func (a *AnimatedValue) advanceBezier() {
	u := a.elapsed / a.duration
	delta := a.target - a.start
	p, dp := a.curve.Value(u), a.curve.slope(u)
	if a.carry == 0 {
		a.current = a.start + delta*p
		a.velocity = delta * dp / a.duration
		return
	}
	// Coast on the inherited velocity while the new curve fades in, so
	// there is no kink at the moment of interruption.
	ramp, dramp := 1.0, 0.0
	if r := u / retargetRamp; r < 1 {
		ramp, dramp = r*r*(3-2*r), 6*r*(1-r)/retargetRamp
	}
	q := 1 - u
	a.current = a.start + delta*p*ramp + a.carry*a.elapsed*q*q*q
	a.velocity = delta*(dp*ramp+p*dramp)/a.duration + a.carry*q*q*(1-4*u)
}

func (a *AnimatedValue) settle() { a.Jump(a.target) }

// Reconfigure switches this value to bezier+duration easing for its
// *next* leg, without disturbing one in flight. Panes reuse one
// persistent AnimatedValue per property (X, Y, W, H, ...) across many
// different events (open, swap, resize, ...), each with its own
// configured curve/duration, so the curve must be switchable
// independently of retargeting.
func (a *AnimatedValue) Reconfigure(curve Bezier, durationSeconds float64) {
	a.next = easing{mode: ModeBezier, curve: curve, duration: durationSeconds}
}

// ReconfigureSpring switches this value to spring easing for its next
// leg. See Reconfigure.
func (a *AnimatedValue) ReconfigureSpring(spring Spring) {
	a.next = easing{mode: ModeSpring, spring: spring}
}

func (a *AnimatedValue) Value() float64  { return min(max(a.current, a.lo), a.hi) }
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
	a.carry = 0
	a.elapsed = 0
	a.done = true
}
