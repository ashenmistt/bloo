package vt

import (
	"testing"
	"time"
)

// TestWriteNeverBlocksWhileReadIsDrained is a regression test for a
// real deadlock: the underlying emulator answers mode/cursor/device
// queries (DECRQM, DSR, DA, ...) over an internal synchronous io.Pipe.
// If nothing ever calls Read to drain a reply, the Write that tries to
// emit it blocks forever — this hung real `glide` the moment nvim sent
// its startup DECRQM probes (modes 2026/2027/2031), which looked like a
// crash/frozen black screen. Every caller of Write MUST keep draining
// Read for the terminal's whole lifetime (see client.Pane).
func TestWriteNeverBlocksWhileReadIsDrained(t *testing.T) {
	term := NewCharmTerminal(80, 24)
	defer term.Close()

	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := term.Read(buf); err != nil {
				return
			}
		}
	}()

	// The exact sequence nvim sends on startup: enter alt screen, then
	// three DECRQM mode queries in a row (synchronized output,
	// grapheme clustering, light/dark mode) — each wants a reply.
	seq := []byte("\x1b[?1049h\x1b[?2026$p\x1b[?2027$p\x1b[?2031$p")

	done := make(chan struct{})
	go func() {
		term.Write(seq)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Write blocked: query replies were not drained (regression)")
	}
}

func TestWritePlainTextAdvancesCursor(t *testing.T) {
	term := NewCharmTerminal(80, 24)
	defer term.Close()
	term.Write([]byte("hi"))
	cell := term.CellAt(0, 0)
	if cell.Content != "h" {
		t.Fatalf("cell(0,0) = %q, want %q", cell.Content, "h")
	}
	pos := term.CursorPosition()
	if pos.X != 2 || pos.Y != 0 {
		t.Fatalf("cursor = %+v, want {2 0}", pos)
	}
}

func TestSGRColorsAndAttrs(t *testing.T) {
	term := NewCharmTerminal(80, 24)
	defer term.Close()
	// Bold + reverse, then a plain "X".
	term.Write([]byte("\x1b[1;7mX\x1b[0m"))
	cell := term.CellAt(0, 0)
	if cell.Content != "X" {
		t.Fatalf("content = %q", cell.Content)
	}
	if !cell.Attrs.Has(AttrBold) {
		t.Fatal("expected AttrBold")
	}
	if !cell.Attrs.Has(AttrReverse) {
		t.Fatal("expected AttrReverse")
	}
}

func TestAltScreenCallback(t *testing.T) {
	term := NewCharmTerminal(80, 24)
	defer term.Close()
	var got []bool
	term.SetCallbacks(Callbacks{AltScreen: func(on bool) { got = append(got, on) }})

	term.Write([]byte("\x1b[?1049h")) // enter alt screen
	if !term.IsAltScreen() {
		t.Fatal("expected alt screen active")
	}
	term.Write([]byte("\x1b[?1049l")) // leave alt screen
	if term.IsAltScreen() {
		t.Fatal("expected alt screen inactive")
	}
	if len(got) != 2 || got[0] != true || got[1] != false {
		t.Fatalf("AltScreen callback sequence = %v, want [true false]", got)
	}
}

func TestApplicationCursorKeysCallback(t *testing.T) {
	term := NewCharmTerminal(80, 24)
	defer term.Close()
	var enabled bool
	term.SetCallbacks(Callbacks{ApplicationCursorKeys: func(e bool) { enabled = e }})
	term.Write([]byte("\x1b[?1h"))
	if !enabled {
		t.Fatal("expected ApplicationCursorKeys callback to fire with true")
	}
	term.Write([]byte("\x1b[?1l"))
	if enabled {
		t.Fatal("expected ApplicationCursorKeys callback to fire with false")
	}
}

func TestBracketedPasteCallback(t *testing.T) {
	term := NewCharmTerminal(80, 24)
	defer term.Close()
	var enabled bool
	term.SetCallbacks(Callbacks{BracketedPaste: func(e bool) { enabled = e }})
	term.Write([]byte("\x1b[?2004h"))
	if !enabled {
		t.Fatal("expected BracketedPaste callback true")
	}
}

func TestMouseReportingModeTransitions(t *testing.T) {
	term := NewCharmTerminal(80, 24)
	defer term.Close()
	var modes []MouseReportMode
	term.SetCallbacks(Callbacks{MouseReportingChanged: func(m MouseReportMode) { modes = append(modes, m) }})

	term.Write([]byte("\x1b[?1000h")) // basic mouse on
	term.Write([]byte("\x1b[?1006h")) // SGR extension on
	term.Write([]byte("\x1b[?1000l")) // basic mouse off (SGR flag alone implies off overall)

	if len(modes) != 3 {
		t.Fatalf("got %d mode transitions, want 3: %v", len(modes), modes)
	}
	if modes[0] != MouseReportX10 {
		t.Fatalf("modes[0] = %v, want MouseReportX10", modes[0])
	}
	if modes[1] != MouseReportSGR {
		t.Fatalf("modes[1] = %v, want MouseReportSGR", modes[1])
	}
	if modes[2] != MouseReportOff {
		t.Fatalf("modes[2] = %v, want MouseReportOff", modes[2])
	}
}

func TestResize(t *testing.T) {
	term := NewCharmTerminal(80, 24)
	defer term.Close()
	term.Resize(100, 30)
	if term.Width() != 100 || term.Height() != 30 {
		t.Fatalf("size = %dx%d, want 100x30", term.Width(), term.Height())
	}
}

func TestCursorHiddenCallback(t *testing.T) {
	term := NewCharmTerminal(80, 24)
	defer term.Close()
	term.Write([]byte("\x1b[?25l")) // hide cursor
	if !term.CursorHidden() {
		t.Fatal("expected cursor hidden")
	}
	term.Write([]byte("\x1b[?25h")) // show cursor
	if term.CursorHidden() {
		t.Fatal("expected cursor visible")
	}
}

func TestWideCJKCellsTakeTwoCells(t *testing.T) {
	term := NewCharmTerminal(80, 24)
	defer term.Close()
	term.Write([]byte("\xe6\x97\xa5")) // U+65E5 "日", a wide CJK character
	cell := term.CellAt(0, 0)
	if cell.Width != 2 {
		t.Fatalf("CJK cell width = %d, want 2", cell.Width)
	}
}
