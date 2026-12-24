package vt

/*
#cgo CFLAGS: -I${SRCDIR}/../../third_party/libghostty-vt/include
// Link the static archive directly (rather than -lghostty-vt, which the
// linker resolves to the sibling .dylib) so the built binary has no
// runtime dependency on finding libghostty-vt.1.dylib via rpath.
#cgo LDFLAGS: ${SRCDIR}/../../third_party/libghostty-vt/lib/libghostty-vt.a
#include <stdlib.h>
#include <string.h>
#include <ghostty/vt.h>

// Forward declarations of the Go-exported callbacks below (standard cgo
// callback-registration idiom: a small C shim casts each one to the
// GhosttyTerminalXFn type ghostty_terminal_set expects, since Go can't
// produce that cast itself).
extern void bloo_write_pty(GhosttyTerminal t, void *userdata, uint8_t *data, size_t len);
extern void bloo_bell(GhosttyTerminal t, void *userdata);
extern void bloo_title_changed(GhosttyTerminal t, void *userdata);
extern void bloo_pwd_changed(GhosttyTerminal t, void *userdata);

static GhosttyResult bloo_set_userdata(GhosttyTerminal t, void *ud) {
  return ghostty_terminal_set(t, GHOSTTY_TERMINAL_OPT_USERDATA, ud);
}
static GhosttyResult bloo_set_write_pty(GhosttyTerminal t) {
  return ghostty_terminal_set(t, GHOSTTY_TERMINAL_OPT_WRITE_PTY, (const void*)bloo_write_pty);
}
static GhosttyResult bloo_set_bell(GhosttyTerminal t) {
  return ghostty_terminal_set(t, GHOSTTY_TERMINAL_OPT_BELL, (const void*)bloo_bell);
}
static GhosttyResult bloo_set_title_changed(GhosttyTerminal t) {
  return ghostty_terminal_set(t, GHOSTTY_TERMINAL_OPT_TITLE_CHANGED, (const void*)bloo_title_changed);
}
static GhosttyResult bloo_set_pwd_changed(GhosttyTerminal t) {
  return ghostty_terminal_set(t, GHOSTTY_TERMINAL_OPT_PWD_CHANGED, (const void*)bloo_pwd_changed);
}

static GhosttyResult bloo_mode_get(GhosttyTerminal t, GhosttyMode mode, bool *value) {
  GhosttyTerminalModeConfig cfg;
  cfg.mode = mode;
  GhosttyResult r = ghostty_terminal_get(t, GHOSTTY_TERMINAL_DATA_MODE, &cfg);
  if (r == GHOSTTY_SUCCESS) {
    *value = cfg.value;
  }
  return r;
}
*/
import "C"

import (
	"fmt"
	"image/color"
	"io"
	"sync"
	"unsafe"
)

// ghosttyTerminal implements Terminal using libghostty-vt via cgo — the
// spec's originally preferred backend, swapped in for
// github.com/charmbracelet/x/vt once a Zig toolchain became available in
// this environment. See charm.go for the backend this replaces; both
// still implement the same Terminal interface.
//
// libghostty-vt has no single "mode changed" push callback the way
// charmvt does (it has TITLE_CHANGED and PWD_CHANGED, but cursor-key
// mode, bracketed paste and mouse-reporting mode changes have no
// callback). Those are polled after every Write via
// GHOSTTY_TERMINAL_DATA_MODE and diffed against the last known value,
// mirroring what charm.go gets for free from charmvt's EnableMode/
// DisableMode callbacks.
type ghosttyTerminal struct {
	handle uintptr
	t      C.GhosttyTerminal
	rs     C.GhosttyRenderState
	rowIt  C.GhosttyRenderStateRowIterator
	cellIt C.GhosttyRenderStateRowCells

	cols, rows int

	// graphemeBuf is C-allocated (not a Go array) so that the GhosttyBuffer
	// struct we hand to the library never has a Go pointer in its ptr
	// field — a Go struct referenced by pointer that itself contains a Go
	// pointer trips cgo's pointer-passing check at runtime (cgocheck).
	// Reused across calls rather than malloc'd per cell/frame.
	graphemeBuf    unsafe.Pointer
	graphemeBufCap C.size_t

	pr *io.PipeReader
	pw *io.PipeWriter

	cb Callbacks

	defaultBg, defaultFg color.Color

	lastCursorKeys      bool
	lastBracketedPaste  bool
	lastMouseBasic      bool
	lastMouseSGR        bool

	muted         bool // drop query replies, see WriteReplay
	snapshotStale bool
	grid          [][]Cell // [y][x], lazily rebuilt from render_state
}

var (
	registryMu sync.Mutex
	registry   = map[uintptr]*ghosttyTerminal{}
	nextHandle uintptr
)

func lookupTerminal(ud unsafe.Pointer) *ghosttyTerminal {
	registryMu.Lock()
	defer registryMu.Unlock()
	return registry[uintptr(ud)]
}

func NewGhosttyTerminal(cols, rows int) Terminal {
	var raw C.GhosttyTerminal
	if res := C.ghostty_terminal_new(nil, &raw, C.uint16_t(cols), C.uint16_t(rows)); res != C.GHOSTTY_SUCCESS {
		panic(fmt.Sprintf("ghostty_terminal_new: result %d", int(res)))
	}

	var rs C.GhosttyRenderState
	if res := C.ghostty_render_state_new(nil, &rs); res != C.GHOSTTY_SUCCESS {
		panic(fmt.Sprintf("ghostty_render_state_new: result %d", int(res)))
	}
	var rowIt C.GhosttyRenderStateRowIterator
	if res := C.ghostty_render_state_row_iterator_new(nil, &rowIt); res != C.GHOSTTY_SUCCESS {
		panic(fmt.Sprintf("ghostty_render_state_row_iterator_new: result %d", int(res)))
	}
	var cellIt C.GhosttyRenderStateRowCells
	if res := C.ghostty_render_state_row_cells_new(nil, &cellIt); res != C.GHOSTTY_SUCCESS {
		panic(fmt.Sprintf("ghostty_render_state_row_cells_new: result %d", int(res)))
	}

	const graphemeBufCap = 256
	graphemeBuf := C.malloc(graphemeBufCap)

	pr, pw := io.Pipe()
	t := &ghosttyTerminal{
		t: raw, rs: rs, rowIt: rowIt, cellIt: cellIt,
		cols: cols, rows: rows,
		graphemeBuf: graphemeBuf, graphemeBufCap: graphemeBufCap,
		pr: pr, pw: pw,
		snapshotStale: true,
	}

	registryMu.Lock()
	nextHandle++
	t.handle = nextHandle
	registry[t.handle] = t
	registryMu.Unlock()

	// t.handle is an opaque integer token, not a real Go pointer, passed
	// through C as the userdata void*; go vet's unsafeptr check flags this
	// conversion but it's the standard cgo pattern for callback userdata.
	C.bloo_set_userdata(raw, unsafe.Pointer(uintptr(t.handle)))
	C.bloo_set_write_pty(raw)
	C.bloo_set_bell(raw)
	C.bloo_set_title_changed(raw)
	C.bloo_set_pwd_changed(raw)

	return t
}

func (t *ghosttyTerminal) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	C.ghostty_terminal_vt_write(t.t, (*C.uint8_t)(unsafe.Pointer(&p[0])), C.size_t(len(p)))
	t.snapshotStale = true
	t.pollModes()
	return len(p), nil
}

// Read drains write_pty replies. See Terminal.Read's doc: every caller
// MUST drain this for the terminal's whole lifetime, or a later Write
// that triggers a reply (DECRQM, cursor position report, ...) blocks
// forever — bloo_write_pty below writes into the other end of the same
// io.Pipe synchronously from inside ghostty_terminal_vt_write.
func (t *ghosttyTerminal) Read(p []byte) (int, error) { return t.pr.Read(p) }

func (t *ghosttyTerminal) Resize(cols, rows int) {
	t.cols, t.rows = cols, rows
	// cell_width_px/cell_height_px only feed image-protocol sizing and
	// in-band size reports, neither of which Bloo uses yet; a fixed
	// placeholder is harmless until that changes.
	C.ghostty_terminal_resize(t.t, C.uint16_t(cols), C.uint16_t(rows), 9, 18)
	t.snapshotStale = true
}

func (t *ghosttyTerminal) Width() int  { return t.cols }
func (t *ghosttyTerminal) Height() int { return t.rows }

func (t *ghosttyTerminal) ensureSnapshot() {
	if !t.snapshotStale {
		return
	}
	C.ghostty_render_state_update(t.rs, t.t)
	C.ghostty_render_state_get(t.rs, C.GHOSTTY_RENDER_STATE_DATA_ROW_ITERATOR, unsafe.Pointer(&t.rowIt))

	grid := make([][]Cell, t.rows)
	for y := 0; y < t.rows && C.ghostty_render_state_row_iterator_next(t.rowIt); y++ {
		C.ghostty_render_state_row_get(t.rowIt, C.GHOSTTY_RENDER_STATE_ROW_DATA_CELLS, unsafe.Pointer(&t.cellIt))
		row := make([]Cell, t.cols)
		for x := 0; x < t.cols && C.ghostty_render_state_row_cells_next(t.cellIt); x++ {
			row[x] = t.readCell(t.cellIt)
		}
		grid[y] = row
	}
	C.ghostty_render_state_clean(t.rs)
	t.grid = grid
	t.snapshotStale = false
}

func (t *ghosttyTerminal) readCell(cells C.GhosttyRenderStateRowCells) Cell {
	var style C.GhosttyStyle
	C.ghostty_render_state_row_cells_get(cells, C.GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_STYLE, unsafe.Pointer(&style))

	gbuf := C.GhosttyBuffer{
		ptr: (*C.uint8_t)(t.graphemeBuf),
		cap: t.graphemeBufCap,
	}
	C.ghostty_render_state_row_cells_get(cells, C.GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_GRAPHEMES_UTF8, unsafe.Pointer(&gbuf))
	content := C.GoStringN((*C.char)(t.graphemeBuf), C.int(gbuf.len))
	if content == "" {
		content = " "
	}

	width := 1
	var raw C.GhosttyCell
	if C.ghostty_render_state_row_cells_get(cells, C.GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_RAW, unsafe.Pointer(&raw)) == C.GHOSTTY_SUCCESS {
		var wide C.GhosttyCellWide
		if C.ghostty_cell_get(raw, C.GHOSTTY_CELL_DATA_WIDE, unsafe.Pointer(&wide)) == C.GHOSTTY_SUCCESS && wide == C.GHOSTTY_CELL_WIDE_WIDE {
			width = 2
		}
	}

	var fg, bg color.Color
	var rgb C.GhosttyColorRgb
	if C.ghostty_render_state_row_cells_get(cells, C.GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_FG_COLOR, unsafe.Pointer(&rgb)) == C.GHOSTTY_SUCCESS {
		fg = color.RGBA{R: uint8(rgb.r), G: uint8(rgb.g), B: uint8(rgb.b), A: 0xff}
	}
	if C.ghostty_render_state_row_cells_get(cells, C.GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_BG_COLOR, unsafe.Pointer(&rgb)) == C.GHOSTTY_SUCCESS {
		bg = color.RGBA{R: uint8(rgb.r), G: uint8(rgb.g), B: uint8(rgb.b), A: 0xff}
	}

	flags := uint16(style.flags)
	var attrs Attr
	if flags&uint16(C.GHOSTTY_STYLE_FLAG_BOLD) != 0 {
		attrs |= AttrBold
	}
	if flags&uint16(C.GHOSTTY_STYLE_FLAG_FAINT) != 0 {
		attrs |= AttrFaint
	}
	if flags&uint16(C.GHOSTTY_STYLE_FLAG_ITALIC) != 0 {
		attrs |= AttrItalic
	}
	if flags&uint16(C.GHOSTTY_STYLE_FLAG_BLINK) != 0 {
		attrs |= AttrBlink
	}
	if flags&uint16(C.GHOSTTY_STYLE_FLAG_INVERSE) != 0 {
		attrs |= AttrReverse
	}
	if flags&uint16(C.GHOSTTY_STYLE_FLAG_INVISIBLE) != 0 {
		attrs |= AttrConceal
	}
	if flags&uint16(C.GHOSTTY_STYLE_FLAG_STRIKETHROUGH) != 0 {
		attrs |= AttrStrikethrough
	}
	// Underline style occupies bits 8-10 (GHOSTTY_STYLE_UNDERLINE_MASK);
	// any nonzero value there means some flavor of underline. Bloo's Attr
	// only distinguishes underlined-or-not, not the curly/double variants.
	if (flags>>8)&0x7 != 0 {
		attrs |= AttrUnderline
	}

	return Cell{Content: content, Width: width, Fg: fg, Bg: bg, Attrs: attrs}
}

func (t *ghosttyTerminal) CellAt(x, y int) Cell {
	t.ensureSnapshot()
	if y < 0 || y >= len(t.grid) || x < 0 || x >= len(t.grid[y]) {
		return Cell{Content: " ", Width: 1}
	}
	return t.grid[y][x]
}

func (t *ghosttyTerminal) ScrollbackLen() int {
	var n C.size_t
	if C.ghostty_terminal_get(t.t, C.GHOSTTY_TERMINAL_DATA_SCROLLBACK_ROWS, unsafe.Pointer(&n)) != C.GHOSTTY_SUCCESS {
		return 0
	}
	return int(n)
}

// ScrollbackCellAt isn't on any hot path today (nothing in Bloo calls it
// yet — see internal/vt doc), so it reads straight from a grid_ref rather
// than through the render_state's row/cell iterators those are built for.
func (t *ghosttyTerminal) ScrollbackCellAt(x, y int) Cell {
	point := C.GhosttyPoint{
		tag: C.GHOSTTY_POINT_TAG_HISTORY,
	}
	coord := (*C.GhosttyPointCoordinate)(unsafe.Pointer(&point.value))
	coord.x = C.uint16_t(x)
	coord.y = C.uint32_t(y)

	var ref C.GhosttyGridRef
	if C.ghostty_terminal_grid_ref(t.t, point, &ref) != C.GHOSTTY_SUCCESS {
		return Cell{Content: " ", Width: 1}
	}

	var style C.GhosttyStyle
	C.ghostty_grid_ref_style(&ref, &style)

	var cps [8]C.uint32_t
	var written C.size_t
	C.ghostty_grid_ref_graphemes(&ref, &cps[0], C.size_t(len(cps)), &written)
	content := string(" ")
	if written > 0 {
		runes := make([]rune, written)
		for i := range runes {
			runes[i] = rune(cps[i])
		}
		content = string(runes)
	}

	flags := uint16(style.flags)
	var attrs Attr
	if flags&uint16(C.GHOSTTY_STYLE_FLAG_BOLD) != 0 {
		attrs |= AttrBold
	}

	return Cell{Content: content, Width: 1, Attrs: attrs}
}

func (t *ghosttyTerminal) CursorPosition() Pos {
	var x, y C.uint16_t
	C.ghostty_terminal_get(t.t, C.GHOSTTY_TERMINAL_DATA_CURSOR_X, unsafe.Pointer(&x))
	C.ghostty_terminal_get(t.t, C.GHOSTTY_TERMINAL_DATA_CURSOR_Y, unsafe.Pointer(&y))
	return Pos{X: int(x), Y: int(y)}
}

func (t *ghosttyTerminal) CursorHidden() bool {
	var visible C.bool
	if C.ghostty_terminal_get(t.t, C.GHOSTTY_TERMINAL_DATA_CURSOR_VISIBLE, unsafe.Pointer(&visible)) != C.GHOSTTY_SUCCESS {
		return false
	}
	return !bool(visible)
}

func (t *ghosttyTerminal) CursorStyle() (CursorStyle, bool) {
	C.ghostty_render_state_update(t.rs, t.t)
	var cursor C.GhosttyRenderStateCursor
	cursor.size = C.size_t(unsafe.Sizeof(cursor))
	if C.ghostty_render_state_get(t.rs, C.GHOSTTY_RENDER_STATE_DATA_CURSOR, unsafe.Pointer(&cursor)) != C.GHOSTTY_SUCCESS {
		return CursorBlock, false
	}
	style := CursorBlock
	switch cursor.visual_style {
	case C.GHOSTTY_CURSOR_STYLE_UNDERLINE:
		style = CursorUnderline
	case C.GHOSTTY_CURSOR_STYLE_BAR:
		style = CursorBar
	}
	return style, bool(cursor.blinking)
}

func (t *ghosttyTerminal) IsAltScreen() bool {
	var screen C.GhosttyTerminalScreen
	if C.ghostty_terminal_get(t.t, C.GHOSTTY_TERMINAL_DATA_ACTIVE_SCREEN, unsafe.Pointer(&screen)) != C.GHOSTTY_SUCCESS {
		return false
	}
	return screen == C.GHOSTTY_TERMINAL_SCREEN_ALTERNATE
}

func (t *ghosttyTerminal) BackgroundColor() color.Color {
	var rgb C.GhosttyColorRgb
	if C.ghostty_terminal_get(t.t, C.GHOSTTY_TERMINAL_DATA_COLOR_BACKGROUND, unsafe.Pointer(&rgb)) != C.GHOSTTY_SUCCESS {
		if t.defaultBg != nil {
			return t.defaultBg
		}
		return color.Black
	}
	return color.RGBA{R: uint8(rgb.r), G: uint8(rgb.g), B: uint8(rgb.b), A: 0xff}
}

func (t *ghosttyTerminal) ForegroundColor() color.Color {
	var rgb C.GhosttyColorRgb
	if C.ghostty_terminal_get(t.t, C.GHOSTTY_TERMINAL_DATA_COLOR_FOREGROUND, unsafe.Pointer(&rgb)) != C.GHOSTTY_SUCCESS {
		if t.defaultFg != nil {
			return t.defaultFg
		}
		return color.White
	}
	return color.RGBA{R: uint8(rgb.r), G: uint8(rgb.g), B: uint8(rgb.b), A: 0xff}
}

func (t *ghosttyTerminal) SetDefaultColors(bg, fg color.Color) {
	t.defaultBg, t.defaultFg = bg, fg
	t.snapshotStale = true // cells hold resolved colors
	bgRGB := toGhosttyRGB(bg)
	fgRGB := toGhosttyRGB(fg)
	C.ghostty_terminal_set(t.t, C.GHOSTTY_TERMINAL_OPT_COLOR_BACKGROUND, unsafe.Pointer(&bgRGB))
	C.ghostty_terminal_set(t.t, C.GHOSTTY_TERMINAL_OPT_COLOR_FOREGROUND, unsafe.Pointer(&fgRGB))
}

func (t *ghosttyTerminal) SetPalette(ansi [16]color.Color) {
	t.snapshotStale = true
	var palette [256]C.GhosttyColorRgb
	C.ghostty_terminal_get(t.t, C.GHOSTTY_TERMINAL_DATA_COLOR_PALETTE_DEFAULT, unsafe.Pointer(&palette[0]))
	for i, c := range ansi {
		palette[i] = toGhosttyRGB(c)
	}
	C.ghostty_terminal_set(t.t, C.GHOSTTY_TERMINAL_OPT_COLOR_PALETTE, unsafe.Pointer(&palette[0]))
}

func toGhosttyRGB(c color.Color) C.GhosttyColorRgb {
	r, g, b, _ := c.RGBA()
	return C.GhosttyColorRgb{r: C.uint8_t(r >> 8), g: C.uint8_t(g >> 8), b: C.uint8_t(b >> 8)}
}

func (t *ghosttyTerminal) SetCallbacks(cb Callbacks) { t.cb = cb }

// pollModes fires the Go-side callbacks for terminal modes that
// libghostty-vt doesn't push on change (see the type doc comment):
// cursor-key encoding, bracketed paste, and mouse reporting. Called
// after every Write, which is the only thing that can change them.
func (t *ghosttyTerminal) pollModes() {
	cursorKeys := t.modeEnabled(C.GHOSTTY_MODE_CURSOR_KEYS)
	if cursorKeys != t.lastCursorKeys {
		t.lastCursorKeys = cursorKeys
		if t.cb.ApplicationCursorKeys != nil {
			t.cb.ApplicationCursorKeys(cursorKeys)
		}
	}

	bracketedPaste := t.modeEnabled(C.GHOSTTY_MODE_BRACKETED_PASTE)
	if bracketedPaste != t.lastBracketedPaste {
		t.lastBracketedPaste = bracketedPaste
		if t.cb.BracketedPaste != nil {
			t.cb.BracketedPaste(bracketedPaste)
		}
	}

	mouseBasic := t.modeEnabled(C.GHOSTTY_MODE_MOUSE_EVENT_NORMAL) ||
		t.modeEnabled(C.GHOSTTY_MODE_MOUSE_EVENT_BUTTON) ||
		t.modeEnabled(C.GHOSTTY_MODE_MOUSE_EVENT_ANY)
	mouseSGR := t.modeEnabled(C.GHOSTTY_MODE_MOUSE_FORMAT_SGR)
	if mouseBasic != t.lastMouseBasic || mouseSGR != t.lastMouseSGR {
		t.lastMouseBasic, t.lastMouseSGR = mouseBasic, mouseSGR
		if t.cb.MouseReportingChanged != nil {
			switch {
			case mouseBasic && mouseSGR:
				t.cb.MouseReportingChanged(MouseReportSGR)
			case mouseBasic:
				t.cb.MouseReportingChanged(MouseReportX10)
			default:
				t.cb.MouseReportingChanged(MouseReportOff)
			}
		}
	}
}

func (t *ghosttyTerminal) modeEnabled(mode C.GhosttyMode) bool {
	var value C.bool
	if C.bloo_mode_get(t.t, mode, &value) != C.GHOSTTY_SUCCESS {
		return false
	}
	return bool(value)
}

func (t *ghosttyTerminal) Close() error {
	t.pr.Close()
	t.pw.Close()
	C.ghostty_render_state_row_cells_free(t.cellIt)
	C.ghostty_render_state_row_iterator_free(t.rowIt)
	C.ghostty_render_state_free(t.rs)
	C.ghostty_terminal_free(t.t)
	C.free(t.graphemeBuf)

	registryMu.Lock()
	delete(registry, t.handle)
	registryMu.Unlock()
	return nil
}

//export bloo_write_pty
func bloo_write_pty(_ C.GhosttyTerminal, userdata unsafe.Pointer, data *C.uint8_t, length C.size_t) {
	t := lookupTerminal(userdata)
	if t == nil || length == 0 || t.muted {
		return
	}
	b := C.GoBytes(unsafe.Pointer(data), C.int(length))
	t.pw.Write(b) //nolint:errcheck // a closed pipe just means the pane is gone
}

//export bloo_bell
func bloo_bell(_ C.GhosttyTerminal, userdata unsafe.Pointer) {
	t := lookupTerminal(userdata)
	if t != nil && t.cb.Bell != nil {
		t.cb.Bell()
	}
}

//export bloo_title_changed
func bloo_title_changed(term C.GhosttyTerminal, userdata unsafe.Pointer) {
	t := lookupTerminal(userdata)
	if t == nil || t.cb.Title == nil {
		return
	}
	var s C.GhosttyString
	if C.ghostty_terminal_get(term, C.GHOSTTY_TERMINAL_DATA_TITLE, unsafe.Pointer(&s)) != C.GHOSTTY_SUCCESS {
		return
	}
	t.cb.Title(C.GoStringN((*C.char)(unsafe.Pointer(s.ptr)), C.int(s.len)))
}

//export bloo_pwd_changed
func bloo_pwd_changed(term C.GhosttyTerminal, userdata unsafe.Pointer) {
	t := lookupTerminal(userdata)
	if t == nil || t.cb.WorkingDirectory == nil {
		return
	}
	var s C.GhosttyString
	if C.ghostty_terminal_get(term, C.GHOSTTY_TERMINAL_DATA_PWD, unsafe.Pointer(&s)) != C.GHOSTTY_SUCCESS {
		return
	}
	t.cb.WorkingDirectory(C.GoStringN((*C.char)(unsafe.Pointer(s.ptr)), C.int(s.len)))
}
