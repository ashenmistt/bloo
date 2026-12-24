package client

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/input"
	"bloo/internal/proto"
)

// recordingLink keeps what would be typed into each pane.
type recordingLink struct {
	*fakeLink
	mu    sync.Mutex
	typed map[uint32]string
}

func record(s *sim) *recordingLink {
	r := &recordingLink{fakeLink: s.link, typed: map[uint32]string{}}
	s.c.conn = r
	return r
}

func (r *recordingLink) Input(id uint32, b []byte) error {
	r.mu.Lock()
	r.typed[id] += string(b)
	r.mu.Unlock()
	return nil
}

func (r *recordingLink) take(id uint32) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	got := r.typed[id]
	delete(r.typed, id)
	return got
}

const queries = "\x1b[c\x1b[6n\x1b]11;?\x07"

func TestReplayDoesNotAnswerQueries(t *testing.T) {
	s := newSim(t)
	r := record(s)
	s.c.handleAttachOk(proto.AttachOk{Panes: []proto.PaneInfo{{ID: 1, Workspace: 1, Cols: 80, Rows: 24}}})
	// Longer than one parse chunk, with live output right behind it.
	s.c.handleReplay(1, []byte(queries+strings.Repeat("x", 3*parseChunkSize)+queries))
	s.c.handleOutput(1, []byte("\x1b[5n"))
	s.settle()
	time.Sleep(50 * time.Millisecond) // replies arrive on another goroutine
	if got := r.take(1); got != "\x1b[0n" {
		t.Fatalf("typed %q, want only the live query's answer", got)
	}
}

func TestNewPaneAnswersQueriesInItsReplay(t *testing.T) {
	s := newSim(t)
	r := record(s)
	s.c.ActionNewPane()
	s.c.handleReplay(1, []byte("\x1b[5n"))
	s.link.confirm()
	s.start()
	s.settle()
	time.Sleep(50 * time.Millisecond)
	if got := r.take(1); got != "\x1b[0n" {
		t.Fatalf("typed %q; a shell asking at startup would hang", got)
	}
}

func TestKeyRepeat(t *testing.T) {
	const delay, interval = 200 * time.Millisecond, 30 * time.Millisecond
	rate := func() (time.Duration, time.Duration) { return delay, interval }
	down := map[ebiten.Key]bool{}
	held := func(k ebiten.Key) bool { return down[k] }
	start := time.Unix(0, 0)
	var r keyRepeater

	down[ebiten.KeyBackspace] = true
	if got := r.poll(start, []ebiten.Key{ebiten.KeyBackspace}, held, rate); len(got) != 1 {
		t.Fatalf("press sent %v", got)
	}
	var at []time.Duration
	for d := time.Duration(0); d < 300*time.Millisecond; d += 5 * time.Millisecond {
		if len(r.poll(start.Add(d), nil, held, rate)) > 0 {
			at = append(at, d)
		}
	}
	want := []time.Duration{200 * time.Millisecond, 230 * time.Millisecond, 260 * time.Millisecond, 290 * time.Millisecond}
	if !slices.Equal(at, want) {
		t.Fatalf("repeated at %v, want %v", at, want)
	}
	// A stall yields one repeat, not a burst.
	if got := r.poll(start.Add(5*time.Second), nil, held, rate); len(got) != 1 {
		t.Fatalf("after a stall sent %v", got)
	}
	if got := r.poll(start.Add(5*time.Second+time.Millisecond), nil, held, rate); len(got) != 0 {
		t.Fatalf("caught up with %v", got)
	}
	down[ebiten.KeyBackspace] = false
	if got := r.poll(start.Add(9*time.Second), nil, held, rate); len(got) != 0 || r.active {
		t.Fatalf("still repeating after release: %v", got)
	}
}

func TestTextGoesBeforeEnter(t *testing.T) {
	s := newSim(t)
	s.open(1)
	r := record(s)
	s.c.sendKeys([]ebiten.Key{ebiten.KeyEnter}, []rune("s"), input.Modifiers{})
	if got := r.take(1); got != "s\r" {
		t.Fatalf("typed %q, want %q", got, "s\r")
	}
}

func TestSetConfigReachesOpenPanes(t *testing.T) {
	s := newSim(t)
	s.open(2)
	cfg := *s.c.cfg
	cfg.Font.InnerPadding, cfg.Font.Size = 0, cfg.Font.Size+4
	cfg.Gaps.Inner += 10
	cfg.Colors.Background = "#102030"
	s.c.SetConfig(&cfg)
	s.start()
	s.settle()
	for id, r := range s.c.layoutRects(1) {
		p := s.c.panes[id]
		if p.X.Value() != r.X || p.W.Value() != r.W {
			t.Errorf("pane %d kept its old place", id)
		}
		if w, h := p.Texture.PixelSize(); float64(w) > p.W.Value() || float64(h) > p.H.Value() {
			t.Errorf("pane %d: %dx%d texture is cut off by %vx%v", id, w, h, p.W.Value(), p.H.Value())
		}
		if r, g, b, _ := p.Term.BackgroundColor().RGBA(); r>>8 != 0x10 || g>>8 != 0x20 || b>>8 != 0x30 {
			t.Errorf("pane %d kept its old background", id)
		}
	}
}

func TestClickFocusesPaneThatUsesTheMouse(t *testing.T) {
	s := newSim(t)
	s.open(2)
	r := record(s)
	s.c.panes[1].Feed([]byte("\x1b[?1000h\x1b[?1006h"))
	// In cmd/bloo's order.
	s.c.FocusAt(300, 300)
	if !s.c.SendMouseEvent(input.MousePress, input.MouseLeft, 300, 300, input.Modifiers{}) {
		t.Fatal("the program did not get the click")
	}
	s.start()
	if s.c.focused != 1 || r.take(1) == "" {
		t.Fatalf("focused = %d, want 1 with the click delivered", s.c.focused)
	}
}
