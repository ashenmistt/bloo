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

func TestAnimatedValueRetargetStartsFromCurrentPosition(t *testing.T) {
	av := NewBezier(0, Linear, 1.0) // 1s linear for easy math
	av.SetTarget(100)
	av.Advance(0.5) // halfway: value should be ~50
	mid := av.Value()
	if !approxEq(mid, 50, 1) {
		t.Fatalf("value at t=0.5 = %v, want ~50", mid)
	}

	// Interrupt: retarget to 0. The new leg must start from `mid`, not
	// from the original start of 0, and must not jump.
	av.SetTarget(0)
	beforeStep := av.Value()
	if beforeStep != mid {
		t.Fatalf("value jumped on retarget: %v != %v", beforeStep, mid)
	}
	av.Advance(0.0001)
	if av.Value() > mid {
		t.Fatalf("value moved away from new target instead of toward it")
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
