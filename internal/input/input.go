// Package input encodes keyboard and mouse events into the byte
// sequences a terminal program expects. It is intentionally independent
// of any GUI toolkit: callers translate toolkit key events into the Key/
// Modifiers types here, keeping this package unit-testable without a
// window.
package input

import (
	"fmt"
)

// Key names special (non-printable-rune) keys. Printable characters are
// represented with Key == KeyNone and the rune passed separately to
// EncodeKey, so that case (e.g. Shift) is already resolved by the
// caller's text-input layer.
type Key int

const (
	KeyNone Key = iota
	KeyEnter
	KeyTab
	KeyBackspace
	KeyEscape
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyHome
	KeyEnd
	KeyPageUp
	KeyPageDown
	KeyInsert
	KeyDelete
	KeyF1
	KeyF2
	KeyF3
	KeyF4
	KeyF5
	KeyF6
	KeyF7
	KeyF8
	KeyF9
	KeyF10
	KeyF11
	KeyF12
)

// Modifiers reports which modifier keys were held. Cmd is Glide's own
// modifier (see the keybind table) and should already have been consumed
// by the caller before reaching EncodeKey; it is included here only so
// callers can assert it was false.
type Modifiers struct {
	Shift, Alt, Ctrl, Cmd bool
}

// EncodeOptions carries the small bits of terminal mode state that affect
// key encoding, as tracked by the vt.Terminal from escape sequences the
// program has sent (e.g. DECCKM for application cursor keys).
type EncodeOptions struct {
	ApplicationCursorKeys bool // DECCKM (CSI ?1h / CSI ?1l)
}

// EncodeKey returns the bytes to write to the pty for one key press, and
// whether the key was recognized at all (false for e.g. a bare modifier
// key with no rune and no Key set).
func EncodeKey(key Key, r rune, mods Modifiers, opts EncodeOptions) ([]byte, bool) {
	if key == KeyNone && r != 0 {
		return encodeRune(r, mods), true
	}
	if seq, ok := namedKeySequence(key, mods, opts); ok {
		return seq, true
	}
	return nil, false
}

func encodeRune(r rune, mods Modifiers) []byte {
	var out []byte
	if mods.Ctrl {
		if c, ok := ctrlCode(r); ok {
			out = []byte{c}
		} else {
			out = []byte(string(r))
		}
	} else {
		out = []byte(string(r))
	}
	if mods.Alt {
		// Standard "meta sends escape" convention: prefix ESC.
		out = append([]byte{0x1B}, out...)
	}
	return out
}

// ctrlCode implements the standard terminal Ctrl+key -> control-code
// mapping (the same table every xterm-like emulator uses).
func ctrlCode(r rune) (byte, bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return byte(r-'a') + 1, true
	case r >= 'A' && r <= 'Z':
		return byte(r-'A') + 1, true
	case r == ' ':
		return 0x00, true
	case r == '[':
		return 0x1B, true
	case r == '\\':
		return 0x1C, true
	case r == ']':
		return 0x1D, true
	case r == '^':
		return 0x1E, true
	case r == '_':
		return 0x1F, true
	case r == '?':
		return 0x7F, true
	default:
		return 0, false
	}
}

// modParam computes the xterm CSI modifier parameter (2=Shift, 3=Alt,
// 4=Shift+Alt, 5=Ctrl, ... 1+bits). 0 means "no modifiers", which xterm
// encodes by omitting the parameter entirely.
func modParam(mods Modifiers) int {
	bits := 0
	if mods.Shift {
		bits |= 1
	}
	if mods.Alt {
		bits |= 2
	}
	if mods.Ctrl {
		bits |= 4
	}
	return bits
}

func csiArrow(letter byte, mods Modifiers, appCursor bool) []byte {
	bits := modParam(mods)
	if bits == 0 {
		if appCursor {
			return []byte{0x1B, 'O', letter}
		}
		return []byte{0x1B, '[', letter}
	}
	return fmt.Appendf(nil, "\x1b[1;%d%c", bits+1, letter)
}

func csiTilde(num int, mods Modifiers) []byte {
	bits := modParam(mods)
	if bits == 0 {
		return fmt.Appendf(nil, "\x1b[%d~", num)
	}
	return fmt.Appendf(nil, "\x1b[%d;%d~", num, bits+1)
}

func namedKeySequence(key Key, mods Modifiers, opts EncodeOptions) ([]byte, bool) {
	switch key {
	case KeyEnter:
		return []byte{'\r'}, true
	case KeyTab:
		if mods.Shift {
			return []byte("\x1b[Z"), true
		}
		return []byte{'\t'}, true
	case KeyBackspace:
		return []byte{0x7F}, true
	case KeyEscape:
		return []byte{0x1B}, true
	case KeyUp:
		return csiArrow('A', mods, opts.ApplicationCursorKeys), true
	case KeyDown:
		return csiArrow('B', mods, opts.ApplicationCursorKeys), true
	case KeyRight:
		return csiArrow('C', mods, opts.ApplicationCursorKeys), true
	case KeyLeft:
		return csiArrow('D', mods, opts.ApplicationCursorKeys), true
	case KeyHome:
		return csiArrow('H', mods, opts.ApplicationCursorKeys), true
	case KeyEnd:
		return csiArrow('F', mods, opts.ApplicationCursorKeys), true
	case KeyPageUp:
		return csiTilde(5, mods), true
	case KeyPageDown:
		return csiTilde(6, mods), true
	case KeyInsert:
		return csiTilde(2, mods), true
	case KeyDelete:
		return csiTilde(3, mods), true
	case KeyF1:
		return []byte("\x1bOP"), true
	case KeyF2:
		return []byte("\x1bOQ"), true
	case KeyF3:
		return []byte("\x1bOR"), true
	case KeyF4:
		return []byte("\x1bOS"), true
	case KeyF5:
		return csiTilde(15, mods), true
	case KeyF6:
		return csiTilde(17, mods), true
	case KeyF7:
		return csiTilde(18, mods), true
	case KeyF8:
		return csiTilde(19, mods), true
	case KeyF9:
		return csiTilde(20, mods), true
	case KeyF10:
		return csiTilde(21, mods), true
	case KeyF11:
		return csiTilde(23, mods), true
	case KeyF12:
		return csiTilde(24, mods), true
	default:
		return nil, false
	}
}

// ---- mouse ----

type MouseButton int

const (
	MouseLeft MouseButton = iota
	MouseMiddle
	MouseRight
	MouseWheelUp
	MouseWheelDown
)

type MouseEventType int

const (
	MousePress MouseEventType = iota
	MouseRelease
	MouseDrag
	MouseWheel
)

// MouseMode is the reporting mode the program last requested via DECSET,
// as tracked by the vt.Terminal.
type MouseMode int

const (
	MouseOff MouseMode = iota
	MouseX10
	MouseSGR
)

func mouseButtonCode(b MouseButton, mods Modifiers) int {
	var code int
	switch b {
	case MouseLeft:
		code = 0
	case MouseMiddle:
		code = 1
	case MouseRight:
		code = 2
	case MouseWheelUp:
		code = 64
	case MouseWheelDown:
		code = 65
	}
	if mods.Shift {
		code |= 4
	}
	if mods.Alt {
		code |= 8
	}
	if mods.Ctrl {
		code |= 16
	}
	return code
}

// EncodeMouse returns the byte sequence for a mouse event, or ok=false if
// mode is MouseOff (the client should fall back to local selection/
// scrollback handling instead of reporting to the program). col/row are
// 1-based cell coordinates.
func EncodeMouse(mode MouseMode, evType MouseEventType, button MouseButton, col, row int, mods Modifiers) ([]byte, bool) {
	if mode == MouseOff {
		return nil, false
	}
	code := mouseButtonCode(button, mods)
	if evType == MouseDrag {
		code |= 32
	}

	switch mode {
	case MouseX10:
		if evType == MouseRelease {
			code = 3 // X10 has no per-button release code
		}
		cb := clampX10(code + 32)
		cx := clampX10(col + 32)
		cy := clampX10(row + 32)
		return []byte{0x1B, '[', 'M', cb, cx, cy}, true
	case MouseSGR:
		final := byte('M')
		if evType == MouseRelease {
			final = 'm'
		}
		return fmt.Appendf(nil, "\x1b[<%d;%d;%d%c", code, col, row, final), true
	default:
		return nil, false
	}
}

func clampX10(v int) byte {
	if v > 255 {
		return 255
	}
	if v < 0 {
		return 0
	}
	return byte(v)
}

// ---- bracketed paste ----

const (
	bracketedPasteStart = "\x1b[200~"
	bracketedPasteEnd   = "\x1b[201~"
)

// WrapBracketedPaste wraps data in bracketed-paste markers if the program
// has enabled that mode (CSI ?2004h); otherwise it returns data as-is.
func WrapBracketedPaste(data []byte, enabled bool) []byte {
	if !enabled {
		return data
	}
	out := make([]byte, 0, len(bracketedPasteStart)+len(data)+len(bracketedPasteEnd))
	out = append(out, bracketedPasteStart...)
	out = append(out, data...)
	out = append(out, bracketedPasteEnd...)
	return out
}
