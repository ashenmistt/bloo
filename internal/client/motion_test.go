package client

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"bloo/internal/config"
	"bloo/internal/layout"
	"bloo/internal/proto"
)

type sentResize struct {
	id         uint32
	cols, rows int
	at         time.Time
}

// fakeLink stands in for blood. It confirms new panes when told to.
type fakeLink struct {
	s       *sim
	nextID  uint32
	created []proto.CreatePane
	resizes []sentResize
	waiting int
}

func (f *fakeLink) CreatePane(ws int, cwd string, cols, rows int) error {
	f.created = append(f.created, proto.CreatePane{Workspace: ws, Cwd: cwd, Cols: cols, Rows: rows})
	f.waiting++
	return nil
}
func (f *fakeLink) Resize(id uint32, cols, rows, _, _ int) error {
	f.resizes = append(f.resizes, sentResize{id, cols, rows, f.s.clock})
	return nil
}
func (f *fakeLink) Input(uint32, []byte) error { return nil }
func (f *fakeLink) ClosePane(uint32) error     { return nil }
func (f *fakeLink) SaveLayout([]byte) error    { return nil }
func (f *fakeLink) Detach() error              { return nil }
func (f *fakeLink) Close() error               { return nil }

func (f *fakeLink) confirm() {
	for ; f.waiting > 0; f.waiting-- {
		f.nextID++
		id := f.nextID
		f.s.c.enqueueControl(func() { f.s.c.handlePaneCreated(id) })
	}
}

// sim drives a Client on a simulated clock.
type sim struct {
	t     *testing.T
	c     *Client
	link  *fakeLink
	clock time.Time
}

func newSim(t *testing.T) *sim {
	t.Helper()
	c, err := newClient(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	s := &sim{t: t, c: c, clock: time.Unix(1000, 0)}
	s.link = &fakeLink{s: s}
	c.conn, c.online = s.link, true
	c.now = func() time.Time { return s.clock }
	c.Resize(2560, 1600, 2)
	t.Cleanup(c.Close)
	return s
}

func (s *sim) step(dt time.Duration) bool {
	s.clock = s.clock.Add(dt)
	return s.c.Update(dt)
}

// start runs one stale post-idle frame, in which confirmed panes open.
func (s *sim) start() bool { return s.step(50 * time.Millisecond) }

// do runs fn the way a key press would, during such a frame.
func (s *sim) do(fn func()) bool {
	s.c.enqueueControl(fn)
	return s.start()
}

func (s *sim) settle() (elapsed time.Duration) {
	s.t.Helper()
	const dt = time.Second / 120
	for s.step(dt) {
		if elapsed += dt; elapsed > 3*time.Second {
			s.t.Fatal("never went idle")
		}
	}
	return elapsed
}

func (s *sim) open(n int) {
	for range n {
		s.c.ActionNewPane()
		s.link.confirm()
		s.start()
		s.settle()
	}
	s.link.resizes = nil
}

func (s *sim) closing() (out []*Pane) {
	for _, p := range s.c.panes {
		if p.closing {
			out = append(out, p)
		}
	}
	return out
}

type state struct{ x, y, w, h, scale, alpha float64 }

func stateOf(p *Pane) state {
	return state{p.X.Value(), p.Y.Value(), p.W.Value(), p.H.Value(), p.Scale.Value(), p.Opacity.Value()}
}

func (a state) diff(b state) state {
	return state{a.x - b.x, a.y - b.y, a.w - b.w, a.h - b.h, a.scale - b.scale, a.alpha - b.alpha}
}

// checkSmooth steps until idle and fails if any pane jumps or changes
// speed abruptly. Limits are per 1/120s frame.
func (s *sim) checkSmooth() {
	s.t.Helper()
	const dt = time.Second / 120
	// The fastest the default springs and curves accelerate over a frame,
	// for a pane crossing half the window.
	limits := state{25, 25, 25, 25, 0.004, 0.03}
	last, vel := map[*Pane]state{}, map[*Pane]state{}
	for _, p := range s.c.panes {
		last[p] = stateOf(p)
	}
	check := func(frame int, p *Pane, name string, accel, limit float64) {
		if math.Abs(accel) > limit {
			s.t.Errorf("frame %d pane %d: %s changed speed by %.4f", frame, p.ID, name, accel)
		}
	}
	for frame := 1; s.step(dt); frame++ {
		if frame > 400 {
			s.t.Fatal("never went idle")
		}
		for _, p := range s.c.panes {
			now := stateOf(p)
			prev, seen := last[p]
			if !seen {
				s.t.Fatalf("pane %d appeared from nowhere", p.ID)
			}
			v := now.diff(prev)
			if old, ok := vel[p]; ok {
				a := v.diff(old)
				check(frame, p, "x", a.x, limits.x)
				check(frame, p, "y", a.y, limits.y)
				check(frame, p, "w", a.w, limits.w)
				check(frame, p, "h", a.h, limits.h)
				check(frame, p, "scale", a.scale, limits.scale)
				check(frame, p, "alpha", a.alpha, limits.alpha)
			}
			last[p], vel[p] = now, v
		}
		for p := range last {
			if s.c.panes[p.ID] == p {
				continue
			}
			if st := last[p]; st.alpha > 0.02 {
				s.t.Errorf("frame %d: pane vanished at alpha %.3f", frame, st.alpha)
			}
			delete(last, p)
		}
	}
}

func TestOpenTrajectory(t *testing.T) {
	s := newSim(t)
	s.open(1)
	s.c.ActionNewPane()
	s.link.confirm()
	if !s.start() {
		t.Fatal("the frame that starts an animation must report it")
	}
	old, p := s.c.panes[1], s.c.panes[2]
	final := s.c.layoutRects(1)[2]
	if got, want := stateOf(p), (state{final.X, final.Y, final.W, final.H, 0.87, 0}); got != want {
		t.Fatalf("new pane starts at %+v, want %+v", got, want)
	}
	if old.W.Value() != 2536 {
		t.Fatalf("neighbour moved %vpx in the frame it started", 2536-old.W.Value())
	}

	// The same instants, reached at 60Hz, 120Hz and irregularly.
	var tables [][]state
	for _, steps := range [][]float64{
		{1. / 60}, {1. / 120}, {0.004, 0.0126666666666667},
	} {
		s := newSim(t)
		s.open(1)
		s.c.ActionNewPane()
		s.link.confirm()
		s.start()
		var rows []state
		at := 0.0
		for i := 0; at < 0.6-1e-9; i++ {
			dt := steps[i%len(steps)]
			at += dt
			s.step(time.Duration(math.Round(dt * 1e9)))
			if k := at * 20; math.Abs(k-math.Round(k)) < 1e-6 {
				rows = append(rows, state{w: s.c.panes[1].W.Value(), x: s.c.panes[2].X.Value(), scale: s.c.panes[2].Scale.Value(), alpha: s.c.panes[2].Opacity.Value()})
			}
		}
		tables = append(tables, rows)
	}
	t.Log("open:   ms  neighbour W  new X   scale   alpha")
	for i, r := range tables[0] {
		t.Logf("      %4d  %11.2f  %5.0f  %.4f  %.4f", (i+1)*50, r.w, r.x, r.scale, r.alpha)
		for _, other := range tables[1:] {
			if d := r.diff(other[i]); math.Abs(d.w) > 0.3 || math.Abs(d.scale) > 3e-4 || math.Abs(d.alpha) > 2e-3 {
				t.Errorf("at %dms frame rates disagree: %+v vs %+v", (i+1)*50, r, other[i])
			}
		}
	}

	s.checkSmooth()
	if len(s.link.resizes) != 1 || s.link.resizes[0].id != 1 {
		t.Errorf("resizes = %+v, want exactly one, for the neighbour", s.link.resizes)
	}
}

// The size a pane is created with is the one it keeps, including for
// panes asked for before the previous one was confirmed.
func TestNewPaneNeverNeedsAResize(t *testing.T) {
	s := newSim(t)
	for range 4 {
		s.c.ActionNewPane()
	}
	s.link.confirm()
	s.start()
	s.checkSmooth()
	if len(s.link.resizes) != 3 {
		// Panes 1 to 3 were each split after they had been requested.
		t.Errorf("resizes = %+v, want one each for panes 1-3", s.link.resizes)
	}
	last := s.c.panes[4]
	if want := s.link.created[3]; last.Cols != want.Cols || last.Rows != want.Rows {
		t.Errorf("last pane is %dx%d, was created %dx%d", last.Cols, last.Rows, want.Cols, want.Rows)
	}
	if got := layout.Leaves(s.c.workspaces[1]); !slices.Equal(got, []uint32{1, 2, 3, 4}) || s.c.focused != 4 {
		t.Errorf("layout %v focused %d", got, s.c.focused)
	}
	for id, p := range s.c.panes {
		if cols, rows := s.c.cellsFor(p.W.Value(), p.H.Value()); p.Cols != cols || p.Rows != rows {
			t.Errorf("pane %d is %dx%d in a %dx%d space", id, p.Cols, p.Rows, cols, rows)
		}
	}
}

func TestCloseTrajectory(t *testing.T) {
	s := newSim(t)
	s.open(2)
	closed := s.c.panes[2]
	cols := closed.Cols
	s.do(s.c.ActionClosePane)
	if s.c.focused != 1 {
		t.Fatalf("focused %d, want 1", s.c.focused)
	}
	if got := stateOf(closed); got.scale != 1 || got.alpha != 1 {
		t.Fatalf("closing starts at %+v", got)
	}
	// Whatever still arrives for it must not reach the snapshot.
	s.c.enqueueOutput(2, []byte("logout\r\n"), false)
	if id, ok := s.c.PaneAt(closed.X.Value()+200, 800); ok {
		t.Errorf("clicked closing pane, got %d", id)
	}

	t.Log("close:  ms  neighbour W  scale   alpha")
	goneAt := -1
	for frame := 1; frame <= 36; frame++ {
		s.step(time.Second / 120)
		if goneAt < 0 && len(s.closing()) == 0 {
			goneAt = frame
		}
		if frame%6 == 0 {
			t.Logf("      %4d  %11.2f  %.4f  %.4f", frame*1000/120, s.c.panes[1].W.Value(), closed.Scale.Value(), closed.Opacity.Value())
		}
	}
	if goneAt < 31 || goneAt > 33 { // max(260ms, 240ms)
		t.Errorf("reaped on frame %d", goneAt)
	}
	if closed.Cols != cols || closed.Scale.Value() != 0.87 {
		t.Errorf("snapshot changed: cols %d -> %d, scale %v", cols, closed.Cols, closed.Scale.Value())
	}
	s.checkSmooth()
	if len(s.link.resizes) != 1 || s.link.resizes[0].id != 1 {
		t.Errorf("resizes = %+v, want exactly one, for the neighbour", s.link.resizes)
	}
}

// frames runs n frames without checking them.
func (s *sim) frames(n int) {
	for range n {
		s.step(time.Second / 120)
	}
}

// interrupted compares a pane's speed across fn, which must not jump it.
func (s *sim) interrupted(p *Pane, fn func()) {
	s.t.Helper()
	const dt = time.Second / 120
	a := stateOf(p)
	s.step(dt)
	b := stateOf(p)
	s.c.enqueueControl(fn)
	s.step(dt) // still on the old course: fn runs after it advances
	mid := stateOf(p)
	s.step(dt)
	c := stateOf(p)
	before, after := b.diff(a), c.diff(mid)
	d := after.diff(before)
	if math.Abs(d.x) > 60 || math.Abs(d.w) > 60 || math.Abs(d.scale) > 0.008 || math.Abs(d.alpha) > 0.06 {
		s.t.Errorf("speed broke when interrupted: %+v -> %+v", before, after)
	}
}

func TestCloseDuringOpen(t *testing.T) {
	s := newSim(t)
	s.open(1)
	s.c.ActionNewPane()
	s.link.confirm()
	s.start()
	s.frames(10)
	p := s.c.panes[2]
	from := stateOf(p)
	s.interrupted(p, s.c.ActionClosePane)
	t.Logf("close-during-open: from scale %.4f alpha %.4f", from.scale, from.alpha)
	for range 5 {
		s.frames(6)
		t.Logf("  neighbour W %8.2f  scale %.4f  alpha %.4f", s.c.panes[1].W.Value(), p.Scale.Value(), p.Opacity.Value())
	}
	s.checkSmooth()
	if len(s.c.panes) != 1 || s.c.panes[1].W.Value() != 2536 {
		t.Errorf("did not return to one full pane")
	}
}

func TestOpenDuringClose(t *testing.T) {
	s := newSim(t)
	s.open(2)
	s.do(s.c.ActionClosePane)
	s.frames(10)
	s.interrupted(s.c.panes[1], func() {
		s.c.ActionNewPane()
		s.link.nextID, s.link.waiting = 3, 0
		s.c.handlePaneCreated(3)
	})
	if len(s.closing()) != 1 {
		t.Error("opening a pane cut the closing one short")
	}
	s.checkSmooth()
}

func TestRapidOpen(t *testing.T) {
	s := newSim(t)
	s.open(1)
	for range 4 {
		s.c.ActionNewPane()
		s.link.confirm()
		s.start()
		s.frames(7)
	}
	s.checkSmooth()
	last := map[uint32]sentResize{}
	for _, r := range s.link.resizes {
		if prev, ok := last[r.id]; ok && r.at.Sub(prev.at) < ptyResizeInterval {
			t.Errorf("pane %d resized twice within %v", r.id, r.at.Sub(prev.at))
		}
		last[r.id] = r
	}
	if len(s.link.resizes) != 4 {
		t.Errorf("%d resizes for 4 splits: %+v", len(s.link.resizes), s.link.resizes)
	}
	t.Logf("rapid open x4: %d resizes", len(s.link.resizes))
}

func TestCloseAll(t *testing.T) {
	s := newSim(t)
	s.open(5)
	for range 5 {
		s.do(s.c.ActionClosePane)
		s.frames(5)
	}
	if n := len(s.closing()); n < 2 {
		t.Errorf("only %d panes still fading", n)
	}
	s.checkSmooth()
	if len(s.c.panes) != 0 || s.c.focused != 0 || s.c.QuitRequested() {
		t.Errorf("%d panes left, focused %d, quit %v", len(s.c.panes), s.c.focused, s.c.QuitRequested())
	}
	s.c.ActionClosePane() // Cmd+Q on an empty window
	if s.start(); s.c.QuitRequested() {
		t.Error("closing nothing quit the app")
	}
}

func TestHeldResizeIsRateLimited(t *testing.T) {
	s := newSim(t)
	s.open(2)
	s.c.ActionFocusDir(layout.Left)
	for range 60 { // a retarget every other frame for a second
		s.c.ActionGrow(layout.Right)
		s.step(time.Second / 120)
		s.c.ActionGrow(layout.Left)
		s.step(time.Second / 120)
	}
	s.c.ActionGrow(layout.Right)
	s.settle()
	n := 0
	for _, r := range s.link.resizes {
		if r.id == 1 {
			n++
		}
	}
	if n < 2 || n > 12 {
		t.Errorf("pane 1 resized %d times in a second", n)
	}
	p := s.c.panes[1]
	if cols, _ := s.c.cellsFor(p.W.Value(), p.H.Value()); p.Cols != cols {
		t.Errorf("ended at %d cols, want %d", p.Cols, cols)
	}
}

func TestWindowResize(t *testing.T) {
	s := newSim(t)
	s.open(2)
	for i := range 60 {
		s.c.Resize(2560-float64(i)*10, 1600, 2)
		s.step(time.Second / 60)
		if p := s.c.panes[1]; !p.RectSettled() || p.W.Value() != s.c.layoutRects(1)[1].W {
			t.Fatal("a live resize must not animate")
		}
	}
	s.settle()
	if n := len(s.link.resizes); n > 2*11 {
		t.Errorf("%d PTY resizes for 60 window events on 2 panes", n)
	}

	// LayoutF reports the same size on every frame.
	s.do(s.c.ActionClosePane)
	s.c.Resize(s.c.winW, 1600, 2)
	if s.c.panes[1].RectSettled() {
		t.Error("an unchanged window size cancelled the animation")
	}
}

func TestFocusAfterClose(t *testing.T) {
	s := newSim(t)
	s.open(4) // 1 | (2 / (3 | 4))
	s.c.setFocus(3, false)
	s.c.ActionClosePane()
	if s.c.focused != 4 {
		t.Errorf("focused %d, want the sibling 4", s.c.focused)
	}
	s.c.setFocus(2, false)
	s.c.ActionClosePane()
	if s.c.focused != 4 {
		t.Errorf("focused %d, want the sibling 4", s.c.focused)
	}
	s.settle()
	for id, p := range s.c.panes {
		if want := map[bool]float64{true: 1}[id == s.c.focused]; p.BorderFocus.Value() != want {
			t.Errorf("pane %d border focus %v, want %v", id, p.BorderFocus.Value(), want)
		}
	}
}

func TestClickFocusStartsFromRest(t *testing.T) {
	s := newSim(t)
	s.open(2)
	s.c.FocusAt(100, 100)
	s.start()
	if p := s.c.panes[1]; s.c.focused != 1 || p.BorderFocus.Value() != 0 || p.PulseGlow.Value() != 0 {
		t.Errorf("focused %d, border already at %v", s.c.focused, p.BorderFocus.Value())
	}
	s.settle()
}

func TestOpenDoesNotPulse(t *testing.T) {
	s := newSim(t)
	s.open(1)
	s.c.ActionNewPane()
	s.link.confirm()
	s.start()
	for s.step(time.Second / 120) {
		for id, p := range s.c.panes {
			if p.PulseGlow.Value() != 0 {
				t.Fatalf("pane %d flared while opening", id)
			}
		}
	}
}

func TestZoom(t *testing.T) {
	s := newSim(t)
	s.open(3)
	s.do(s.c.ActionToggleZoom)
	if !s.c.panes[3].raised {
		t.Error("a zooming pane must paint on top")
	}
	s.checkSmooth()
	if a := s.c.panes[1].Opacity.Value(); a != 0 {
		t.Errorf("pane behind zoom has alpha %v", a)
	}
	if id, _ := s.c.PaneAt(100, 100); id != 3 {
		t.Errorf("click hit %d behind the zoomed pane", id)
	}
	if n := len(s.link.resizes); n != 1 {
		t.Errorf("%d resizes for a zoom, want 1", n)
	}
	s.do(s.c.ActionToggleZoom)
	s.checkSmooth()
	if s.c.panes[1].Opacity.Value() != 1 || s.c.panes[3].raised {
		t.Error("unzoom left something behind")
	}

	s.c.ActionToggleZoom()
	s.settle()
	s.open(1)
	if len(s.c.zoomed) != 0 || s.c.panes[1].Opacity.Value() != 1 || s.c.focused != 4 {
		t.Error("a new pane must open in the unzoomed layout")
	}
}

func TestWorkspaceSlide(t *testing.T) {
	s := newSim(t)
	s.open(1)
	offsets := func() map[int]float64 {
		if tr := s.c.transition; tr != nil {
			return map[int]float64{tr.from: s.c.workspaceOffset(tr.from), tr.to: s.c.workspaceOffset(tr.to)}
		}
		return map[int]float64{s.c.currentWorkspace: 0}
	}
	visible := func(x float64) bool { return math.Abs(x) < s.c.winW }

	s.c.ActionSwitchWorkspace(2)
	if x := offsets(); x[1] != 0 || x[2] != s.c.winW {
		t.Fatalf("a higher workspace must come in from the right: %v", x)
	}
	prev := offsets()
	speed := map[int]float64{}
	frame := 0
	// 1 -> 2 -> 1 -> 2 -> 3 -> 1, each one interrupting the last.
	for _, n := range []int{0, 1, 2, 3, 1} {
		if n != 0 {
			s.c.ActionSwitchWorkspace(n)
		}
		for range 8 {
			s.step(time.Second / 120)
			frame++
			now := offsets()
			for ws, x := range now {
				old, seen := prev[ws]
				if !seen {
					if visible(x) && math.Abs(x) < s.c.winW*0.75 {
						t.Errorf("frame %d: workspace %d popped in at %.0f", frame, ws, x)
					}
					continue
				}
				if v, ok := speed[ws]; ok && math.Abs(x-old-v) > 90 {
					t.Errorf("frame %d: workspace %d went from %.1f to %.1f px/frame", frame, ws, v, x-old)
				}
				speed[ws] = x - old
			}
			for ws := range speed {
				if _, ok := now[ws]; !ok {
					delete(speed, ws)
				}
			}
			prev = now
			if tr := s.c.transition; tr != nil && (tr.progress < 0 || tr.progress > 1) {
				t.Errorf("progress %v", tr.progress)
			}
		}
	}
	s.settle()
	if s.c.transition != nil || s.c.currentWorkspace != 1 {
		t.Error("slide did not end on workspace 1")
	}
}

func TestMoveToWorkspace(t *testing.T) {
	s := newSim(t)
	s.open(2)
	s.do(func() { s.c.ActionMoveToWorkspace(2) })
	p := s.c.panes[2]
	if p.Workspace != 1 || s.c.focused != 1 {
		t.Error("the pane must fade out where it was")
	}
	s.checkSmoothExcept(p)
	if p.Workspace != 2 || p.Opacity.Value() != 1 || p.W.Value() != 2536 {
		t.Errorf("did not land: ws %d %+v", p.Workspace, stateOf(p))
	}
	s.c.ActionSwitchWorkspace(2)
	if s.c.focused != 2 {
		t.Errorf("focused %d on arrival, want the moved pane", s.c.focused)
	}
	s.settle()
}

// checkSmoothExcept is for panes that legitimately relocate unseen.
func (s *sim) checkSmoothExcept(p *Pane) {
	s.t.Helper()
	prev := p.Opacity.Value()
	for s.step(time.Second / 120) {
		a := p.Opacity.Value()
		if p.Workspace == s.c.currentWorkspace && prev-a > 0.1 {
			s.t.Errorf("alpha dropped from %.3f to %.3f", prev, a)
		}
		prev = a
	}
}

func TestBorderAngleSurvivesIdle(t *testing.T) {
	s := newSim(t)
	s.open(1)
	before := s.c.borderAngle
	s.clock = s.clock.Add(time.Hour)
	if s.start(); s.c.borderAngle-before > 0.04 {
		t.Errorf("gradient jumped %v rad after idle", s.c.borderAngle-before)
	}
	if s.step(time.Second / 120) {
		t.Error("a resting client must go idle")
	}
}

func TestAnimationsOff(t *testing.T) {
	s := newSim(t)
	s.c.cfg.Animation.Enabled = false
	check := func(what string) {
		t.Helper()
		if s.start() {
			t.Errorf("%s animated", what)
		}
	}
	for range 3 {
		s.c.ActionNewPane()
		s.link.confirm()
		check("open")
	}
	s.c.ActionToggleZoom()
	check("zoom")
	s.c.ActionClosePane()
	check("close")
	if len(s.c.panes) != 2 {
		t.Errorf("%d panes, want 2", len(s.c.panes))
	}
	s.c.ActionMoveToWorkspace(2)
	check("move")
	s.c.ActionSwitchWorkspace(2)
	check("switch")
}

// The server streams a pane's first output before announcing the pane.
func TestEarlyOutputIsKept(t *testing.T) {
	s := newSim(t)
	s.c.ActionNewPane()
	s.c.enqueueOutput(1, []byte("hi"), false)
	s.start()
	s.link.confirm()
	s.start()
	if got := s.c.panes[1].Term.CellAt(0, 0).Content; got != "h" {
		t.Errorf("first cell = %q, want h", got)
	}
}

func TestAttachReconcilesLayout(t *testing.T) {
	s := newSim(t)
	// Pane 2 exited while detached, 3 was moved to workspace 4, and 5 was
	// never saved.
	tree := &layout.Node{Ratio: 0.5, First: layout.NewLeaf(1), Second: layout.NewLeaf(2)}
	blob := encodeLayoutBlob(map[int]*layout.Node{2: tree, 4: layout.NewLeaf(3)}, map[int]uint32{2: 2})
	s.c.handleAttachOk(proto.AttachOk{LayoutBlob: blob, Panes: []proto.PaneInfo{
		{ID: 5, Workspace: 2, Cols: 80, Rows: 24}, {ID: 1, Workspace: 2, Cols: 80, Rows: 24}, {ID: 3, Workspace: 2, Cols: 80, Rows: 24},
	}})
	if got := layout.Leaves(s.c.workspaces[2]); !slices.Equal(got, []uint32{1, 5}) {
		t.Errorf("workspace 2 = %v", got)
	}
	if s.c.panes[3].Workspace != 4 || s.c.currentWorkspace != 2 || s.c.focused != 1 || len(s.c.zoomed) != 0 {
		t.Errorf("pane 3 on %d, current %d, focused %d, zoomed %v", s.c.panes[3].Workspace, s.c.currentWorkspace, s.c.focused, s.c.zoomed)
	}
	for id, p := range s.c.panes {
		if !p.RectSettled() || p.Opacity.Value() != 1 {
			t.Errorf("restored pane %d animated in", id)
		}
	}
}

// TestLastPaneThenNewPane runs a real blood on a private socket: it exits
// with its last pane, and the next new pane has to bring it back.
func TestLastPaneThenNewPane(t *testing.T) {
	dir, err := os.MkdirTemp("", "bloo-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if out, err := exec.Command("go", "build", "-o", filepath.Join(dir, "blood"), "bloo/cmd/blood").CombinedOutput(); err != nil {
		t.Fatalf("building blood: %v\n%s", err, out)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", dir)
	socket := filepath.Join(dir, "blood.sock")

	c, err := New(config.Default(), socket, "main")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	c.Resize(2560, 1600, 2)
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s", what)
			}
			c.Update(time.Second / 120)
		}
	}
	prompt := func() bool {
		p := c.focusedPane()
		return p != nil && p.Term.CellAt(0, 0).Content != ""
	}
	gone := func() bool { return len(c.panes) == 0 }
	until("first prompt", prompt)

	c.ActionClosePane()
	until("blood to exit", func() bool { return gone() && !c.online })
	if _, err := os.Stat(socket); err == nil {
		t.Error("blood exited but left its socket behind")
	}

	start := time.Now()
	c.ActionNewPane()
	until("a pane after blood restarted", prompt)
	t.Logf("restart to first prompt: %v", time.Since(start).Round(time.Millisecond))

	// Without waiting for blood to notice.
	for i := range 5 {
		c.ActionClosePane()
		for range i {
			c.Update(time.Second / 120)
			time.Sleep(time.Millisecond)
		}
		c.ActionNewPane()
		until(fmt.Sprintf("reopening, round %d", i), prompt)
	}

	// The shell exiting by itself.
	c.conn.Input(c.focused, []byte("exit\r"))
	until("the shell to exit", func() bool { return gone() && !c.online })
	if c.QuitRequested() {
		t.Error("losing blood quit the app")
	}
	c.ActionNewPane()
	until("a pane after exit", prompt)
	c.ActionClosePane()
	until("the end", func() bool { return gone() && !c.online })
}

func TestZoomSurvivesReattach(t *testing.T) {
	s := newSim(t)
	tree := &layout.Node{Ratio: 0.5, First: layout.NewLeaf(1), Second: layout.NewLeaf(2)}
	s.c.handleAttachOk(proto.AttachOk{
		LayoutBlob: encodeLayoutBlob(map[int]*layout.Node{1: tree}, map[int]uint32{1: 2}),
		Panes:      []proto.PaneInfo{{ID: 1, Workspace: 1, Cols: 80, Rows: 24}, {ID: 2, Workspace: 1, Cols: 80, Rows: 24}},
	})
	if s.c.zoomed[1] != 2 || s.c.focused != 2 {
		t.Fatalf("zoomed = %v, focused = %d, want pane 2 for both", s.c.zoomed, s.c.focused)
	}
}

func TestFailedSpawnBringsBackHint(t *testing.T) {
	s := newSim(t)
	s.c.ActionNewPane() // the server never answers
	for range 120 * 7 {
		s.step(time.Second / 120)
	}
	if s.c.hint.alpha.Value() == 0 {
		t.Fatal("no pane and no hint: the window is invisible")
	}
}
