package client

import "bloo/internal/input"

// PaneAt hit-tests the current workspace's panes at screen pixel (x,y).
// Closing panes and those behind a zoomed one can't be hit. While panes
// overlap mid-animation the one on top wins: the focused one, then the
// newest.
func (c *Client) PaneAt(x, y float64) (id uint32, ok bool) {
	for _, p := range c.panesInWorkspace(c.currentWorkspace) {
		px, py, pw, ph := p.X.Value(), p.Y.Value(), p.W.Value(), p.H.Value()
		if p.closing || p.departing || c.hiddenByZoom(p) ||
			x < px || x >= px+pw || y < py || y >= py+ph {
			continue
		}
		if p.ID == c.focused {
			return p.ID, true
		}
		id, ok = max(id, p.ID), true
	}
	return id, ok
}

// FocusAt focuses whichever pane is under (x,y), if any. Used for
// click-to-focus. cmd/bloo polls the mouse before Update, so the change
// itself waits for Update to have advanced the clock.
func (c *Client) FocusAt(x, y float64) {
	if id, ok := c.PaneAt(x, y); ok && id != c.focused {
		c.enqueueControl(func() {
			if p := c.panes[id]; p != nil && p.Workspace == c.currentWorkspace {
				c.setFocus(id, true)
			}
		})
	}
}

// CellAt converts a screen pixel position into (col,row) within
// whichever pane is under it, for mouse reporting.
func (c *Client) CellAt(x, y float64) (paneID uint32, col, row int, ok bool) {
	id, found := c.PaneAt(x, y)
	if !found {
		return 0, 0, 0, false
	}
	p := c.panes[id]
	cw, ch := p.Texture.CellSize()
	pad := p.Texture.Padding()
	col = int((x - p.X.Value() - pad) / cw)
	row = int((y - p.Y.Value() - pad) / ch)
	return id, col, row, true
}

// SendMouseEvent forwards a mouse event to whichever pane is under
// (x,y), if that pane's program has requested mouse reporting. It
// returns false if nothing was sent (e.g. mouse reporting isn't
// enabled there), so the caller can fall back to local behavior
// (click-to-focus, or scrolling back through local scrollback).
func (c *Client) SendMouseEvent(evType input.MouseEventType, button input.MouseButton, x, y float64, mods input.Modifiers) bool {
	id, col, row, ok := c.CellAt(x, y)
	if !ok {
		return false
	}
	p := c.panes[id]
	if p.MouseMode == input.MouseOff {
		return false
	}
	data, ok := input.EncodeMouse(p.MouseMode, evType, button, col+1, row+1, mods)
	if !ok {
		return false
	}
	_ = c.conn.Input(id, data)
	return true
}
