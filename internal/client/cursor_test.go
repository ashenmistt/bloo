package client

import (
	"testing"
	"time"

	"bloo/internal/anim"
	"bloo/internal/config"
	"bloo/internal/layout"
	"bloo/internal/render"
	"bloo/internal/vt"
)

func cursorTestClient(t *testing.T) (*Client, *Pane) {
	t.Helper()
	atlas, err := render.NewAtlas(13, 1.0)
	if err != nil {
		t.Fatalf("NewAtlas: %v", err)
	}
	c := &Client{
		cfg: config.Default(), atlas: atlas, scale: 1, winW: 800, winH: 600,
		panes: map[uint32]*Pane{}, workspaces: map[int]*layout.Node{}, currentWorkspace: 1, focused: 1,
	}
	p := addCursorTestPane(t, c, 1, 1, 0)
	return c, p
}

func addCursorTestPane(t *testing.T, c *Client, id uint32, ws int, x float64) *Pane {
	t.Helper()
	p := NewPane(id, ws, "/", 40, 20, c.atlas, x, 0, 400, 600, c.cfg, 1, nil)
	t.Cleanup(func() { p.Term.Close() })
	c.panes[id] = p
	return p
}

// The cursor must cover exactly the cell its glyph is drawn in, padding
// included.
func TestCursorShape(t *testing.T) {
	c, p := cursorTestClient(t)
	cw, ch := p.Texture.CellSize()

	p.Feed([]byte("hello\r\nworld"))
	x, y := p.Texture.CellOrigin(5, 1)
	for _, tt := range []struct {
		seq   string
		style vt.CursorStyle
		want  rectangle
	}{
		{"\x1b[2 q", vt.CursorBlock, rectangle{x, y, x + cw, y + ch}},
		{"\x1b[4 q", vt.CursorUnderline, rectangle{x, y + ch - 2, x + cw, y + ch}},
		{"\x1b[6 q", vt.CursorBar, rectangle{x, y, x + 2, y + ch}},
	} {
		p.Feed([]byte(tt.seq))
		if _, style, r := c.cursorShape(p); style != tt.style || r != tt.want {
			t.Errorf("%q: style %v rect %v, want %v %v", tt.seq, style, r, tt.style, tt.want)
		}
	}

	// Both halves of a wide glyph give the whole glyph.
	p.Feed([]byte("\x1b[2 q\x1b[H日"))
	x, y = p.Texture.CellOrigin(0, 0)
	want := rectangle{x, y, x + 2*cw, y + ch}
	for _, seq := range []string{"\x1b[1;1H", "\x1b[1;2H"} {
		p.Feed([]byte(seq))
		if cell, _, r := c.cursorShape(p); r != want || cell.Content != "日" {
			t.Errorf("%q: cell %q rect %v, want %v", seq, cell.Content, r, want)
		}
	}
}

func TestUpdateCursorTrail(t *testing.T) {
	const dt = time.Second / 120
	c, p := cursorTestClient(t)
	idle := func() {
		t.Helper()
		for range 200 {
			if !c.updateCursorTrail(dt) {
				return
			}
		}
		t.Fatal("never idle")
	}
	idle()

	p.Feed([]byte("\x1b[10;30H"))
	c.updateCursorTrail(dt)
	if c.updateCursorTrail(dt); !c.trail.running {
		t.Fatal("no trail for a jump")
	}
	idle()

	// A workspace switch: the tail starts at the old cursor on screen, and
	// slides out together with its pane.
	old := newPaneTransform(p, 0).screen(c.trail.corners[3])
	addCursorTestPane(t, c, 2, 2, 100)
	c.transition = &wsTransition{from: 1, to: 2, progress: anim.NewBezier(0, anim.Linear, 1), direction: 1}
	c.currentWorkspace, c.focused = 2, 2
	c.updateCursorTrail(0)
	at := newPaneTransform(c.panes[2], c.workspaceOffset(2))
	if got := at.screen(c.trail.corners[3]); got != old {
		t.Fatalf("tail starts at %v, want %v", got, old)
	}
	c.transition = nil
	idle()

	c.cfg.Cursor.TrailMs = 0
	c.panes[2].Feed([]byte("\x1b[10;30H"))
	if c.updateCursorTrail(dt) || c.updateCursorTrail(dt) || c.trail.running {
		t.Fatal("trail while turned off")
	}
}
