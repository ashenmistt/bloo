// Package vt defines Bloo's terminal-emulator interface and selects an
// implementation. The spec's preferred backend is libghostty-vt via
// cgo, built with Zig; this environment has no Zig toolchain available,
// so per the spec's own fallback clause ("use it only if the libghostty
// build blocks progress") this package uses the pure-Go
// github.com/charmbracelet/x/vt instead. Both the chosen and the
// not-taken backend sit behind the same Terminal interface, so swapping
// later means adding one more implementation of this interface, not
// touching any caller.
package vt

import "image/color"

type Attr uint8

const (
	AttrBold Attr = 1 << iota
	AttrFaint
	AttrItalic
	AttrUnderline
	AttrBlink
	AttrReverse
	AttrConceal
	AttrStrikethrough
)

func (a Attr) Has(bit Attr) bool { return a&bit != 0 }

// Cell is one grid cell: a grapheme cluster plus its style. Fg/Bg nil
// means "terminal default color", matching the underlying library's
// convention, so renderers can apply their own default/theme color.
type Cell struct {
	Content string
	Width   int
	Fg, Bg  color.Color
	Attrs   Attr
}

type CursorStyle int

const (
	CursorBlock CursorStyle = iota
	CursorUnderline
	CursorBar
)

type Pos struct{ X, Y int }

// Callbacks mirror the terminal mode changes Bloo's client cares about:
// enough to drive the window title, alt-screen texture swap, cursor
// visibility/style, input encoding (application cursor keys, bracketed
// paste) and mouse event reporting.
type Callbacks struct {
	Bell                  func()
	Title                 func(string)
	AltScreen             func(bool)
	CursorVisibility      func(visible bool)
	CursorStyle           func(style CursorStyle, blink bool)
	ApplicationCursorKeys func(enabled bool) // DECCKM, mode 1
	BracketedPaste        func(enabled bool) // mode 2004
	MouseReportingChanged func(mode MouseReportMode)
	WorkingDirectory      func(string)
}

// MouseReportMode mirrors internal/input.MouseMode without importing
// that package (keeps vt dependency-free of input); client glue code
// converts between the two.
type MouseReportMode int

const (
	MouseReportOff MouseReportMode = iota
	MouseReportX10
	MouseReportSGR
)

// Terminal is the interface every emulator backend implements. Write
// feeds it raw PTY output bytes to parse (the client never touches the
// real PTY — the server does — so Terminal never writes back to a PTY
// itself).
type Terminal interface {
	Write(p []byte) (int, error)
	// Read drains terminal-generated replies to queries the running
	// program sent (DECRQM mode reports, cursor position reports,
	// device attributes, etc.). The underlying emulator synthesizes
	// these over an internal synchronous pipe: if nothing ever reads
	// them, a later Write that needs to emit one blocks forever. Every
	// caller that Writes to a Terminal MUST also drain Read for its
	// whole lifetime (see client.Pane, which runs this on its own
	// goroutine and forwards the bytes back to the real PTY).
	Read(p []byte) (int, error)
	Resize(cols, rows int)
	Width() int
	Height() int

	CellAt(x, y int) Cell
	ScrollbackLen() int
	ScrollbackCellAt(x, y int) Cell

	CursorPosition() Pos
	CursorHidden() bool
	CursorStyle() (style CursorStyle, blink bool)

	IsAltScreen() bool
	BackgroundColor() color.Color
	ForegroundColor() color.Color
	// SetDefaultColors sets both the terminal's current and
	// reset-to-on-OSC-111 default fg/bg. Without this, a fresh
	// emulator's BackgroundColor()/ForegroundColor() return concrete
	// black/white (not nil), so a caller's "nil means use my theme"
	// fallback never triggers and every pane ends up black-on-white
	// regardless of configured theme colors.
	SetDefaultColors(bg, fg color.Color)
	// SetPalette sets ANSI colors 0-15.
	SetPalette(ansi [16]color.Color)

	SetCallbacks(Callbacks)
	Close() error
}

// WriteReplay writes old output without answering the queries in it. Only
// the ghostty backend, the one the client uses, can stay quiet.
func WriteReplay(t Terminal, p []byte) {
	if g, ok := t.(*ghosttyTerminal); ok {
		g.muted = true
		defer func() { g.muted = false }()
	}
	t.Write(p) //nolint:errcheck // like every other Write, it can't fail
}
