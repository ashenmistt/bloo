package vt

import (
	"image/color"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	charmvt "github.com/charmbracelet/x/vt"
)

// charmTerminal implements Terminal using github.com/charmbracelet/x/vt.
// Per the package doc: "each terminal is only ever touched from one
// goroutine" (the same constraint the spec states for libghostty-vt), so
// this wraps the plain, non-locking *charmvt.Emulator rather than
// SafeEmulator — the client's render loop is that one goroutine.
type charmTerminal struct {
	em *charmvt.Emulator

	mouseBasic bool // any of modes 1000/1002/1003 enabled
	mouseSGR   bool // mode 1006 enabled

	cb Callbacks
}

func NewCharmTerminal(cols, rows int) Terminal {
	t := &charmTerminal{em: charmvt.NewEmulator(cols, rows)}
	t.em.SetCallbacks(charmvt.Callbacks{
		Bell: func() {
			if t.cb.Bell != nil {
				t.cb.Bell()
			}
		},
		Title: func(s string) {
			if t.cb.Title != nil {
				t.cb.Title(s)
			}
		},
		AltScreen: func(on bool) {
			if t.cb.AltScreen != nil {
				t.cb.AltScreen(on)
			}
		},
		CursorVisibility: func(visible bool) {
			if t.cb.CursorVisibility != nil {
				t.cb.CursorVisibility(visible)
			}
		},
		CursorStyle: func(style charmvt.CursorStyle, blink bool) {
			if t.cb.CursorStyle != nil {
				t.cb.CursorStyle(convertCursorStyle(style), blink)
			}
		},
		WorkingDirectory: func(dir string) {
			if t.cb.WorkingDirectory != nil {
				t.cb.WorkingDirectory(dir)
			}
		},
		EnableMode:  func(m ansi.Mode) { t.handleMode(m, true) },
		DisableMode: func(m ansi.Mode) { t.handleMode(m, false) },
	})
	return t
}

func (t *charmTerminal) handleMode(mode ansi.Mode, enabled bool) {
	dec, ok := mode.(ansi.DECMode)
	if !ok {
		return
	}
	switch dec {
	case ansi.ModeCursorKeys:
		if t.cb.ApplicationCursorKeys != nil {
			t.cb.ApplicationCursorKeys(enabled)
		}
	case ansi.ModeBracketedPaste:
		if t.cb.BracketedPaste != nil {
			t.cb.BracketedPaste(enabled)
		}
	case ansi.ModeMouseNormal, ansi.ModeMouseButtonEvent, ansi.ModeMouseAnyEvent:
		t.mouseBasic = enabled
		t.notifyMouseMode()
	case ansi.ModeMouseExtSgr:
		t.mouseSGR = enabled
		t.notifyMouseMode()
	}
}

func (t *charmTerminal) notifyMouseMode() {
	if t.cb.MouseReportingChanged == nil {
		return
	}
	switch {
	case t.mouseBasic && t.mouseSGR:
		t.cb.MouseReportingChanged(MouseReportSGR)
	case t.mouseBasic:
		t.cb.MouseReportingChanged(MouseReportX10)
	default:
		t.cb.MouseReportingChanged(MouseReportOff)
	}
}

func convertCursorStyle(s charmvt.CursorStyle) CursorStyle {
	switch s {
	case charmvt.CursorUnderline:
		return CursorUnderline
	case charmvt.CursorBar:
		return CursorBar
	default:
		return CursorBlock
	}
}

func (t *charmTerminal) Write(p []byte) (int, error) { return t.em.Write(p) }
func (t *charmTerminal) Read(p []byte) (int, error)  { return t.em.Read(p) }
func (t *charmTerminal) Resize(cols, rows int)       { t.em.Resize(cols, rows) }
func (t *charmTerminal) Width() int                  { return t.em.Width() }
func (t *charmTerminal) Height() int                 { return t.em.Height() }

func (t *charmTerminal) CellAt(x, y int) Cell {
	return t.themed(convertCell(t.em.CellAt(x, y)))
}

// themed applies the palette: the emulator leaves basic colors symbolic.
func (t *charmTerminal) themed(c Cell) Cell {
	if b, ok := c.Fg.(ansi.BasicColor); ok {
		c.Fg = t.em.IndexedColor(int(b))
	}
	if b, ok := c.Bg.(ansi.BasicColor); ok {
		c.Bg = t.em.IndexedColor(int(b))
	}
	return c
}

func (t *charmTerminal) ScrollbackLen() int { return t.em.ScrollbackLen() }

func (t *charmTerminal) ScrollbackCellAt(x, y int) Cell {
	return t.themed(convertCell(t.em.ScrollbackCellAt(x, y)))
}

func (t *charmTerminal) CursorPosition() Pos {
	p := t.em.CursorPosition()
	return Pos{X: p.X, Y: p.Y}
}

func (t *charmTerminal) CursorHidden() bool { return t.em.CursorHidden() }

func (t *charmTerminal) CursorStyle() (CursorStyle, bool) {
	style, blink := t.em.CursorStyle()
	return convertCursorStyle(style), blink
}

func (t *charmTerminal) IsAltScreen() bool            { return t.em.IsAltScreen() }
func (t *charmTerminal) BackgroundColor() color.Color { return t.em.BackgroundColor() }
func (t *charmTerminal) ForegroundColor() color.Color { return t.em.ForegroundColor() }

func (t *charmTerminal) SetDefaultColors(bg, fg color.Color) {
	t.em.SetDefaultBackgroundColor(bg)
	t.em.SetBackgroundColor(bg)
	t.em.SetDefaultForegroundColor(fg)
	t.em.SetForegroundColor(fg)
}

func (t *charmTerminal) SetPalette(ansi [16]color.Color) {
	for i, c := range ansi {
		t.em.SetIndexedColor(i, c)
	}
}

func (t *charmTerminal) SetCallbacks(cb Callbacks) { t.cb = cb }
func (t *charmTerminal) Close() error              { return t.em.Close() }

func convertCell(c *uv.Cell) Cell {
	if c == nil {
		return Cell{Content: " ", Width: 1}
	}
	var attrs Attr
	if c.Style.Attrs&uv.AttrBold != 0 {
		attrs |= AttrBold
	}
	if c.Style.Attrs&uv.AttrFaint != 0 {
		attrs |= AttrFaint
	}
	if c.Style.Attrs&uv.AttrItalic != 0 {
		attrs |= AttrItalic
	}
	if c.Style.Attrs&uv.AttrBlink != 0 {
		attrs |= AttrBlink
	}
	if c.Style.Attrs&uv.AttrReverse != 0 {
		attrs |= AttrReverse
	}
	if c.Style.Attrs&uv.AttrConceal != 0 {
		attrs |= AttrConceal
	}
	if c.Style.Attrs&uv.AttrStrikethrough != 0 {
		attrs |= AttrStrikethrough
	}
	if c.Style.Underline != ansi.UnderlineNone {
		attrs |= AttrUnderline
	}
	width := c.Width
	if width <= 0 {
		width = 1
	}
	content := c.Content
	if content == "" {
		content = " "
	}
	return Cell{
		Content: content,
		Width:   width,
		Fg:      c.Style.Fg,
		Bg:      c.Style.Bg,
		Attrs:   attrs,
	}
}
