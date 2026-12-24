package client

import (
	"math"
	"sync"
	"time"

	"bloo/internal/anim"
	"bloo/internal/config"
	"bloo/internal/input"
	"bloo/internal/layout"
	"bloo/internal/render"
	"bloo/internal/vt"
)

// Pane is one terminal: emulator state, its GPU texture, and the
// animated properties that let it glide around the screen.
type Pane struct {
	ID        uint32
	Workspace int
	Cwd       string

	Term    vt.Terminal
	Texture *render.PaneTexture

	// Cols/Rows is the terminal's size. It is set once to the final size
	// as a layout change starts, not on every frame of it.
	Cols, Rows   int
	lastResizeAt time.Time

	X, Y, W, H *anim.AnimatedValue
	Opacity    *anim.AnimatedValue
	Scale      *anim.AnimatedValue
	// BorderFocus crossfades 0 (unfocused) -> 1 (focused) for the
	// border color/glow.
	BorderFocus *anim.AnimatedValue
	// PulseGlow briefly flares (jumps to 1, decays to 0) on a focus
	// change, added on top of BorderFocus's steady glow so the new
	// focus "pops" for a moment before settling.
	PulseGlow *anim.AnimatedValue

	Dirty bool // content changed since last texture render

	ApplicationCursorKeys bool
	BracketedPasteMode    bool
	MouseMode             input.MouseMode

	ScrollOffset int // lines scrolled back from live (best-effort, see Render)

	title string

	// closing panes are frozen snapshots on their way out: no input,
	// output, focus or resizes, and no longer part of any layout.
	closing bool
	// departing panes are fading out before they reappear on another
	// workspace. Workspace is still the one they are leaving.
	departing bool
	// raised panes are zooming in or out and paint above their neighbours.
	raised bool

	// inbox holds PTY output queued by the socket-reader goroutine
	// (ServerConn.readLoop). It is only ever drained on the main
	// goroutine (see Client.parsePanes), since the terminal
	// emulator is not thread-safe and must only be touched from one
	// goroutine, per spec.
	inboxMu sync.Mutex
	inbox   []byte
	replay  int // leading bytes of inbox that are history, see FeedReplay

	// restored panes existed before this client attached, so their replay
	// is history. A new pane's holds its shell's first live output.
	restored bool
}

// QueueOutput is safe to call from any goroutine; it just appends to
// the inbox. Draining and parsing happens separately, on the main
// goroutine, respecting the per-frame parse budget.
func (p *Pane) QueueOutput(data []byte) {
	if len(data) == 0 {
		return
	}
	p.inboxMu.Lock()
	p.inbox = append(p.inbox, data...)
	p.inboxMu.Unlock()
}

// QueueReplay queues output from before this client attached.
func (p *Pane) QueueReplay(data []byte) {
	p.inboxMu.Lock()
	p.inbox = append(p.inbox, data...)
	p.replay = len(p.inbox)
	p.inboxMu.Unlock()
}

// takeInbox hands over ownership of all currently queued bytes, the first
// replay of which are history, resetting the inbox. Must only be called
// from the main goroutine.
func (p *Pane) takeInbox() (data []byte, replay int) {
	p.inboxMu.Lock()
	defer p.inboxMu.Unlock()
	data, replay = p.inbox, p.replay
	p.inbox, p.replay = nil, 0
	return data, replay
}

// How far from its target a spring may stop without anyone noticing.
const (
	rectRest  = 0.25       // physical pixels
	scaleRest = 0.0002     // about a quarter pixel at the edges of a large pane
	alphaRest = 0.5 / 0xff // half a colour level
)

// NewPane constructs a pane and starts its query-reply drain goroutine.
// sendInput is called (from that goroutine, never the main goroutine)
// with bytes the emulator synthesized in response to a query the
// program sent (DECRQM, cursor position reports, device attributes,
// ...) — these must round-trip back to the real PTY, exactly like a
// real terminal answering the program that's asking it questions.
// Without draining Read, Term.Write can block forever the moment the
// emulator needs to emit one of these (it's backed by a synchronous
// io.Pipe) — see the package doc on Terminal.Read.
func NewPane(id uint32, workspace int, cwd string, cols, rows int, atlas *render.Atlas, x, y, w, h float64, cfg *config.Config, scale float64, sendInput func([]byte)) *Pane {
	term := vt.NewGhosttyTerminal(cols, rows)
	padding, lineThickness := paneTextureMetrics(cfg, scale)
	p := &Pane{
		ID: id, Workspace: workspace, Cwd: cwd,
		Term:    term,
		Texture: render.NewPaneTexture(atlas, cols, rows, parseHexColor(cfg.Colors.Foreground), parseHexColor(cfg.Colors.Background), padding, lineThickness),
		Cols:    cols, Rows: rows,
		X: anim.NewBezier(x, anim.Snappy, 0).Rest(rectRest), Y: anim.NewBezier(y, anim.Snappy, 0).Rest(rectRest),
		W: anim.NewBezier(w, anim.Snappy, 0).Rest(rectRest), H: anim.NewBezier(h, anim.Snappy, 0).Rest(rectRest),
		Opacity:     anim.NewBezier(1, anim.Snappy, 0).Rest(alphaRest).Range(0, 1),
		Scale:       anim.NewBezier(1, anim.Snappy, 0).Rest(scaleRest),
		BorderFocus: anim.NewBezier(0, anim.Snappy, 0).Rest(alphaRest).Range(0, 1),
		PulseGlow:   anim.NewBezier(0, anim.Snappy, 0).Rest(alphaRest).Range(0, 1),
		Dirty:       true,
	}
	p.applyColors(cfg)
	term.SetCallbacks(vt.Callbacks{
		Title:                 func(s string) { p.title = s },
		ApplicationCursorKeys: func(e bool) { p.ApplicationCursorKeys = e },
		BracketedPaste:        func(e bool) { p.BracketedPasteMode = e },
		MouseReportingChanged: func(m vt.MouseReportMode) { p.MouseMode = convertMouseMode(m) },
	})
	go p.drainQueryReplies(sendInput)
	return p
}

func (p *Pane) applyColors(cfg *config.Config) {
	p.Term.SetDefaultColors(parseHexColor(cfg.Colors.Background), parseHexColor(cfg.Colors.Foreground))
	p.Term.SetPalette(parsePalette(cfg.Colors.Palette))
	p.Dirty = true
}

// paneTextureMetrics derives a pane texture's padding and hairline
// (underline/strikethrough) thickness from the configured logical
// values and the current device scale factor. Rendering happens
// entirely in physical pixels (see Client.rescale), so every logical
// config dimension is scaled exactly once, here — both NewPane and
// Client.rescale (which rebuilds every pane's texture when the scale
// changes) go through this one place.
func paneTextureMetrics(cfg *config.Config, scale float64) (padding, lineThickness float64) {
	return cfg.Font.InnerPadding * scale, math.Max(math.Round(scale), 1)
}

// drainQueryReplies runs for the pane's whole lifetime, exiting once
// Term.Close() causes the underlying pipe to return io.EOF.
func (p *Pane) drainQueryReplies(sendInput func([]byte)) {
	buf := make([]byte, 4096)
	for {
		n, err := p.Term.Read(buf)
		if n > 0 && sendInput != nil {
			cp := make([]byte, n)
			copy(cp, buf[:n])
			sendInput(cp)
		}
		if err != nil {
			return
		}
	}
}

func convertMouseMode(m vt.MouseReportMode) input.MouseMode {
	switch m {
	case vt.MouseReportX10:
		return input.MouseX10
	case vt.MouseReportSGR:
		return input.MouseSGR
	default:
		return input.MouseOff
	}
}

// Feed writes PTY output into the emulator and marks the pane dirty so
// the next frame re-renders its texture.
func (p *Pane) Feed(data []byte) {
	if len(data) == 0 {
		return
	}
	p.Term.Write(data)
	p.Dirty = true
}

// FeedReplay is Feed for history: its queries were answered long ago, and
// answering again would type the reply into whatever runs now.
func (p *Pane) FeedReplay(data []byte) {
	vt.WriteReplay(p.Term, data)
	p.Dirty = true
}

func (p *Pane) jumpRect(r layout.Rect) {
	p.X.Jump(r.X)
	p.Y.Jump(r.Y)
	p.W.Jump(r.W)
	p.H.Jump(r.H)
}

// RectSettled reports whether the pane has finished gliding.
func (p *Pane) RectSettled() bool {
	return p.W.Done() && p.H.Done() && p.X.Done() && p.Y.Done()
}

func (p *Pane) moving() bool {
	return !p.RectSettled() || !p.Opacity.Done() || !p.Scale.Done() || !p.BorderFocus.Done() || !p.PulseGlow.Done()
}

// faded reports whether a pane on its way out is finished with it.
func (p *Pane) faded() bool {
	return p.Opacity.Done() && p.Scale.Done() && p.Opacity.Value() == 0
}
