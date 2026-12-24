package anim

import (
	"math"
	"testing"
)

func approxEq(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestBezierEndpoints(t *testing.T) {
	for _, c := range []Bezier{Linear, Snappy, Bouncy} {
		if c.Value(0) != 0 {
			t.Fatalf("%+v Value(0) = %v, want 0", c, c.Value(0))
		}
		if c.Value(1) != 1 {
			t.Fatalf("%+v Value(1) = %v, want 1", c, c.Value(1))
		}
	}
}

func TestBezierOutOfRangeClamped(t *testing.T) {
	if Snappy.Value(-1) != 0 {
		t.Fatal("Value(-1) should clamp to 0")
	}
	if Snappy.Value(2) != 1 {
		t.Fatal("Value(2) should clamp to 1")
	}
}

func TestLinearBezierIsIdentity(t *testing.T) {
	// Control points (0,0),(1,1) make x(s) == y(s) for every s, so the
	// resulting easing curve is the identity line y = t.
	for _, t64 := range []float64{0.01, 0.1, 0.25, 0.5, 0.75, 0.9, 0.99} {
		got := Linear.Value(t64)
		if !approxEq(got, t64, 1e-6) {
			t.Fatalf("Linear.Value(%v) = %v, want %v", t64, got, t64)
		}
	}
}

func TestSnappyEaseOutIsFastAtStart(t *testing.T) {
	// Y1=1 on Snappy means the curve starts steep: early progress should
	// run ahead of linear time.
	if Snappy.Value(0.1) <= 0.1 {
		t.Fatalf("Snappy.Value(0.1) = %v, want > 0.1 (ease-out should be fast at start)", Snappy.Value(0.1))
	}
	if Snappy.Value(0.5) <= 0.5 {
		t.Fatalf("Snappy.Value(0.5) = %v, want > 0.5", Snappy.Value(0.5))
	}
}

func TestBouncyOvershoots(t *testing.T) {
	max := 0.0
	for i := 1; i < 100; i++ {
		v := Bouncy.Value(float64(i) / 100)
		if v > max {
			max = v
		}
	}
	if max <= 1.0 {
		t.Fatalf("Bouncy curve never exceeded 1.0 (max=%v), expected overshoot", max)
	}
}

func TestBezierMonotonicForStandardEaseCurves(t *testing.T) {
	prev := -1.0
	for i := 0; i <= 100; i++ {
		v := Snappy.Value(float64(i) / 100)
		if v < prev-1e-9 {
			t.Fatalf("Snappy curve not monotonic at step %d: %v < %v", i, v, prev)
		}
		prev = v
	}
}

func TestAnimatedValueBezierReachesTarget(t *testing.T) {
	av := NewBezier(0, Snappy, 0.2)
	av.SetTarget(100)
	if av.Done() {
		t.Fatal("should not be done immediately after SetTarget")
	}
	for i := 0; i < 1000 && !av.Done(); i++ {
		av.Advance(0.001)
	}
	if !av.Done() {
		t.Fatal("animation never finished")
	}
	if av.Value() != 100 {
		t.Fatalf("final value = %v, want 100", av.Value())
	}
}

// An interrupted value must continue from where it is, at the speed it
// has, and still arrive on time.
func TestBezierRetargetIsContinuous(t *testing.T) {
	for _, curve := range []Bezier{Linear, Snappy, Bouncy, {0.65, 0.05, 0.36, 1}} {
		av := NewBezier(0, curve, 1.0)
		av.SetTarget(100)
		av.Advance(0.3)
		before, velocity := av.Value(), av.velocity
		av.SetTarget(0)
		if av.Value() != before {
			t.Fatalf("%v: value jumped on retarget: %v != %v", curve, av.Value(), before)
		}
		const h = 1e-5
		av.Advance(h)
		if got := (av.Value() - before) / h; !approxEq(got, velocity, 0.5+math.Abs(velocity)*0.01) {
			t.Errorf("%v: velocity broke on retarget: %v -> %v", curve, velocity, got)
		}
		av.Advance(1)
		if !av.Done() || av.Value() != 0 {
			t.Errorf("%v: did not arrive: %v", curve, av.Value())
		}
	}
}

func TestReconfigureLeavesLegInFlightAlone(t *testing.T) {
	av := NewBezier(0, Linear, 1.0)
	av.SetTarget(100)
	av.Advance(0.5)
	av.Reconfigure(Snappy, 0.1)
	av.SetTarget(100)
	av.Advance(0.1)
	if !approxEq(av.Value(), 60, 1e-6) {
		t.Fatalf("value = %v, want 60", av.Value())
	}
}

func TestSpringIsFrameRateIndependent(t *testing.T) {
	for name, s := range map[string]Spring{
		"under":    {Stiffness: 238.1191, Damping: 24.21279333},
		"critical": {Stiffness: 225, Damping: 30},
		"over":     {Stiffness: 100, Damping: 60},
		"mass":     {Stiffness: 300, Damping: 20, Mass: 2},
	} {
		// Every division of the same 0.2s must land on the same point.
		run := func(steps []float64) (x, v float64) {
			x, v = 0, 400
			for _, dt := range steps {
				x, v = s.Step(x, v, 1000, dt)
			}
			return
		}
		even := func(n int) []float64 {
			out := make([]float64, n)
			for i := range out {
				out[i] = 0.2 / float64(n)
			}
			return out
		}
		wantX, wantV := run(even(1))
		for _, steps := range [][]float64{even(12), even(24), {0.05, 0.001, 0.0333, 0.0157, 0.1}} {
			if x, v := run(steps); !approxEq(x, wantX, 1e-9) || !approxEq(v, wantV, 1e-8) {
				t.Errorf("%s: %d steps landed on (%v, %v), want (%v, %v)", name, len(steps), x, v, wantX, wantV)
			}
		}
		// And the solution must satisfy m*x'' = -k*x - c*x'.
		const h = 1e-6
		x, v := s.Step(0, 400, 1000, 0.1)
		_, v2 := s.Step(x, v, 1000, h)
		mass := max(s.Mass, 1)
		want := (-s.Stiffness*(x-1000) - s.Damping*v) / mass
		if got := (v2 - v) / h; !approxEq(got, want, math.Abs(want)*0.01+1) {
			t.Errorf("%s: acceleration %v, want %v", name, got, want)
		}
	}
}

func TestSpringRestScalesWithUnit(t *testing.T) {
	settle := func(eps float64) (seconds, snap float64) {
		av := NewSpring(0, Spring{Stiffness: 238.1191, Damping: 24.21279333}).Rest(eps)
		av.SetTarget(1000)
		for !av.Done() {
			prev := av.Value()
			av.Advance(1.0 / 120)
			seconds += 1.0 / 120
			snap = math.Abs(av.Value() - prev)
		}
		return
	}
	coarse, snap := settle(0.25)
	if snap > 0.5 { // that frame's own motion plus at most the threshold
		t.Errorf("the stopping frame moved the value by %v", snap)
	}
	if fine, _ := settle(1e-3); coarse > 0.75 || coarse >= fine {
		t.Errorf("0.25px rest took %vs, 0.001px took %vs", coarse, fine)
	}
}

func TestUndampedSpringStops(t *testing.T) {
	av := NewSpring(0, Spring{Stiffness: 100})
	av.SetTarget(1)
	for range 60 * 11 {
		av.Advance(1.0 / 60)
	}
	if !av.Done() || av.Value() != 1 {
		t.Fatal("undamped spring never stopped")
	}
}

func TestRangeBoundsOvershoot(t *testing.T) {
	av := NewBezier(0, Bouncy, 0.2).Range(0, 1)
	av.SetTarget(1)
	for !av.Done() {
		av.Advance(0.005)
		if v := av.Value(); v < 0 || v > 1 {
			t.Fatalf("value %v left its range", v)
		}
	}
}

func TestAnimatedValueJumpCancelsAnimation(t *testing.T) {
	av := NewBezier(0, Snappy, 1.0)
	av.SetTarget(100)
	av.Advance(0.1)
	av.Jump(42)
	if av.Value() != 42 || av.Target() != 42 || !av.Done() {
		t.Fatalf("Jump did not fully reset state: value=%v target=%v done=%v", av.Value(), av.Target(), av.Done())
	}
}

func TestSpringReachesTargetAndSettles(t *testing.T) {
	av := NewSpring(0, Spring{Stiffness: 300, Damping: 30})
	av.SetTarget(10)
	for i := 0; i < 10000 && !av.Done(); i++ {
		av.Advance(1.0 / 120)
	}
	if !av.Done() {
		t.Fatal("spring never settled")
	}
	if !approxEq(av.Value(), 10, 1e-2) {
		t.Fatalf("spring settled at %v, want ~10", av.Value())
	}
}

func TestReconfigureSwitchesCurveForNextAnimation(t *testing.T) {
	av := NewBezier(0, Snappy, 1.0)
	av.SetTarget(100)
	av.Advance(1.1) // settle
	if !av.Done() || av.Value() != 100 {
		t.Fatalf("expected settled at 100, got %v done=%v", av.Value(), av.Done())
	}

	av.Reconfigure(Linear, 1.0)
	av.SetTarget(0)
	av.Advance(0.5)
	if !approxEq(av.Value(), 50, 1) {
		t.Fatalf("after reconfigure to Linear, value at t=0.5 = %v, want ~50", av.Value())
	}
}

func TestSpringRetargetPreservesVelocity(t *testing.T) {
	av := NewSpring(0, Spring{Stiffness: 300, Damping: 30})
	av.SetTarget(10)
	for i := 0; i < 30; i++ {
		av.Advance(1.0 / 120)
	}
	velBefore := av.velocity

	// Retargeting mid-flight must not reset velocity to 0 (that's what
	// makes springs "retarget even more naturally" per the spec).
	av.SetTarget(5)
	if av.velocity != velBefore {
		t.Fatalf("velocity changed on retarget: %v != %v", av.velocity, velBefore)
	}
}
