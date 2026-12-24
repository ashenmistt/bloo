package client

import (
	"math"
	"sync"
	"time"

	"bloo/internal/anim"
	"bloo/internal/config"
	"bloo/internal/input"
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

	// Cols/Rows is the terminal's *actual* size right now. Per spec,
	// this is deliberately kept stale during an animation (resized only
	// once the animation settles) to avoid reflowing the shell on every
	// frame.
	Cols, Rows int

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

	pendingResize     bool
	lastRectSettledAt time.Time

	// inbox holds PTY output queued by the socket-reader goroutine
	// (ServerConn.readLoop). It is only ever drained on the main
	// goroutine (see Client.drainPaneOutput), since the terminal
	// emulator is not thread-safe and must only be touched from one
	// goroutine, per spec.
	inboxMu sync.Mutex
	inbox   []byte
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

// takeInbox hands over ownership of all currently queued bytes,
// resetting the inbox. Must only be called from the main goroutine.
func (p *Pane) takeInbox() []byte {
	p.inboxMu.Lock()
	data := p.inbox
	p.inbox = nil
	p.inboxMu.Unlock()
	return data
}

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
	term.SetDefaultColors(parseHexColor(cfg.Colors.Background), parseHexColor(cfg.Colors.Foreground))
	padding, lineThickness, backgroundOpacity := paneTextureMetrics(cfg, scale)
	p := &Pane{
		ID: id, Workspace: workspace, Cwd: cwd,
		Term:    term,
		Texture: render.NewPaneTexture(atlas, cols, rows, parseHexColor(cfg.Colors.Foreground), parseHexColor(cfg.Colors.Background), padding, lineThickness, backgroundOpacity),
		Cols:    cols, Rows: rows,
		X: anim.NewBezier(x, anim.Snappy, 0), Y: anim.NewBezier(y, anim.Snappy, 0),
		W: anim.NewBezier(w, anim.Snappy, 0), H: anim.NewBezier(h, anim.Snappy, 0),
		Opacity:     anim.NewBezier(1, anim.Snappy, 0),
		Scale:       anim.NewBezier(1, anim.Snappy, 0),
		BorderFocus: anim.NewBezier(0, anim.Snappy, 0),
		PulseGlow:   anim.NewBezier(0, anim.Snappy, 0),
		Dirty:       true,
	}
	term.SetCallbacks(vt.Callbacks{
		Title:                 func(s string) { p.title = s },
		ApplicationCursorKeys: func(e bool) { p.ApplicationCursorKeys = e },
		BracketedPaste:        func(e bool) { p.BracketedPasteMode = e },
		MouseReportingChanged: func(m vt.MouseReportMode) { p.MouseMode = convertMouseMode(m) },
	})
	go p.drainQueryReplies(sendInput)
	return p
}

// paneTextureMetrics derives a pane texture's padding and hairline
// (underline/strikethrough) thickness from the configured logical
// values and the current device scale factor. Rendering happens
// entirely in physical pixels (see Client.rescale), so every logical
// config dimension is scaled exactly once, here — both NewPane and
// Client.rescale (which rebuilds every pane's texture when the scale
// changes) go through this one place.
func paneTextureMetrics(cfg *config.Config, scale float64) (padding, lineThickness, backgroundOpacity float64) {
	return cfg.Font.InnerPadding * scale, math.Max(math.Round(scale), 1), cfg.Colors.BackgroundOpacity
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

// RectSettled reports whether the pane's position/size animation has
// fully settled (used to decide when it's safe to resize the PTY).
func (p *Pane) RectSettled() bool {
	return p.W.Done() && p.H.Done() && p.X.Done() && p.Y.Done()
}

// TargetCellSize computes cols/rows for the pane's *target* rect (i.e.
// its final size once the animation settles), using the texture's cell
// size. Resize should only be sent once RectSettled is true and this
// differs from Cols/Rows.
func (p *Pane) TargetCellSize(gapPaddingW, gapPaddingH float64) (cols, rows int) {
	cw, ch := p.Texture.CellSize()
	w := p.W.Target() - gapPaddingW
	h := p.H.Target() - gapPaddingH
	cols = max(int(w/cw), 1)
	rows = max(int(h/ch), 1)
	return
}
