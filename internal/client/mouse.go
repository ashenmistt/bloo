package client

import "bloo/internal/input"

// PaneAt hit-tests the current workspace's panes (not the zoomed-out
// ones, if any pane is zoomed) at screen pixel (x,y).
func (c *Client) PaneAt(x, y float64) (uint32, bool) {
	ws := c.currentWorkspace
	if zoomedID, ok := c.zoomed[ws]; ok {
		return zoomedID, true
	}
	for id, p := range c.panesInWorkspace(ws) {
		px, py, pw, ph := p.X.Value(), p.Y.Value(), p.W.Value(), p.H.Value()
		if x >= px && x < px+pw && y >= py && y < py+ph {
			return id, true
		}
	}
	return 0, false
}

// FocusAt focuses whichever pane is under (x,y), if any. Used for
// click-to-focus.
func (c *Client) FocusAt(x, y float64) {
	if id, ok := c.PaneAt(x, y); ok && id != c.focused {
		c.setFocus(id)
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
