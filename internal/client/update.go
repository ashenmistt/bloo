package client

import (
	"math"
	"time"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/anim"
	"bloo/internal/input"
	"bloo/internal/layout"
	"bloo/internal/platform"
)

const parseBudget = 3 * time.Millisecond

func (c *Client) LastParseTime() time.Duration { return c.lastParseTime }

func (c *Client) pendingOutputRemains() bool {
	for _, p := range c.panes {
		p.inboxMu.Lock()
		has := len(p.inbox) > 0
		p.inboxMu.Unlock()
		if has {
			return true
		}
	}
	return false
}

// QuitRequested reports whether Cmd+D or Cmd+Q fired this session (both
// detach; quitting the client is "the same as detach" per spec).
func (c *Client) QuitRequested() bool { return c.quitRequested }

// ConsumeToggleHUD reports and clears whether Cmd+Shift+P fired this
// frame. HUD visibility itself is cmd/bloo's concern, not Client's.
func (c *Client) ConsumeToggleHUD() bool {
	v := c.toggleHUDRequested
	c.toggleHUDRequested = false
	return v
}

// ConsumeCopyRequested/ConsumePasteRequested report and clear
// Cmd+C/Cmd+V. Reading/writing the system clipboard is cmd/bloo's
// concern (it has no business logic of its own, so it lives outside
// Client); ConsumePasteRequested is paired with a cmd/bloo-side
// clipboard read that then calls ActionPaste(text).
func (c *Client) ConsumeCopyRequested() bool {
	v := c.copyRequested
	c.copyRequested = false
	return v
}

func (c *Client) ConsumePasteRequested() bool {
	v := c.pasteRequested
	c.pasteRequested = false
	return v
}

// Update advances one frame of client-side state: animations, dispatcher
// actions, keyboard/text input to the focused pane, server events and
// resizes. It reports whether anything is still animating (the caller uses
// this to decide whether to keep driving frames or go idle).
func (c *Client) Update(dt time.Duration) (stillAnimating bool) {
	now := c.now()

	// Before anything can start a new animation: dt covers the time up to
	// this frame, and after an idle gap it is stale, so an animation that
	// starts now must first be drawn at exactly its starting point.
	c.advance(dt.Seconds())
	c.dropStalePending()

	for _, action := range c.dispatcher.Poll(now) {
		c.dispatch(action)
	}

	if c.pollTextAndKeyInput(now) {
		stillAnimating = true
	}

	// Output is taken first so that it can't overtake the control message
	// that introduces its pane.
	output := c.takeOutputQueue()
	c.drainControlQueue()
	c.routeOutput(output)
	c.lastParseTime = c.parsePanes(parseBudget)
	if c.pendingOutputRemains() {
		// A firehose pane (e.g. `cat hugefile`) exhausted this frame's
		// parse budget: keep driving frames so the rest gets consumed,
		// instead of going idle with a backlog still queued.
		stillAnimating = true
	}

	if c.fitTerminals(now) {
		stillAnimating = true
	}
	c.finishPanes()

	for _, p := range c.panes {
		if p.moving() {
			stillAnimating = true
		}
	}
	if c.transition != nil {
		stillAnimating = true
	}

	if c.updateHint(dt) {
		stillAnimating = true
	}

	// Last, so the trail follows the cursor to where this frame draws it.
	if c.updateCursorTrail(dt) {
		stillAnimating = true
	}
	return stillAnimating
}

// maxBorderStep keeps the gradient from visibly turning over an idle gap.
const maxBorderStep = 0.05

// advance moves every animation already in flight by dt seconds.
func (c *Client) advance(dt float64) {
	for _, p := range c.panes {
		p.X.Advance(dt)
		p.Y.Advance(dt)
		p.W.Advance(dt)
		p.H.Advance(dt)
		p.Opacity.Advance(dt)
		p.Scale.Advance(dt)
		p.BorderFocus.Advance(dt)
		p.PulseGlow.Advance(dt)
		if p.RectSettled() {
			p.raised = false
		}
		if p.PulseGlow.Done() && p.PulseGlow.Value() == 1 {
			p.PulseGlow.Reconfigure(anim.Snappy, float64(c.cfg.Border.FocusPulseMs)/1000)
			p.PulseGlow.SetTarget(0)
		}
	}
	c.advanceSlide(dt)

	// The border gradient turns only while frames are being drawn for some
	// other reason. The spec's "~0% CPU when idle" is a hard requirement,
	// and a purely cosmetic rotation is not worth keeping the display link
	// alive for.
	if rotation := c.cfg.Border.RotationSeconds; rotation > 0 {
		c.borderAngle = math.Mod(c.borderAngle+min(dt, maxBorderStep)*2*math.Pi/rotation, 2*math.Pi)
	}
}

// parsePanes feeds each pane's queued bytes into its terminal emulator
// in bounded chunks, stopping once the shared budget is spent and
// carrying the rest over to next frame's inbox. This is what keeps a
// pane running `cat hugefile` from ever stalling an animation: parsing
// shares a thread with rendering (per spec), so it must yield.
const parseChunkSize = 8 * 1024

func (c *Client) parsePanes(budget time.Duration) time.Duration {
	start := time.Now()
	for _, p := range c.panes {
		if time.Since(start) >= budget {
			break
		}
		data, replay := p.takeInbox()
		if len(data) == 0 {
			continue
		}
		offset := 0
		for offset < len(data) {
			end := min(offset+parseChunkSize, len(data))
			if offset < replay {
				end = min(end, replay)
				p.FeedReplay(data[offset:end])
			} else {
				p.Feed(data[offset:end])
			}
			offset = end
			if time.Since(start) >= budget {
				break
			}
		}
		if offset < len(data) {
			// Ran out of budget mid-pane: requeue the remainder ahead
			// of anything the reader goroutine has added meanwhile.
			leftover := data[offset:]
			p.inboxMu.Lock()
			p.inbox = append(leftover, p.inbox...)
			p.replay = max(replay-offset, 0)
			p.inboxMu.Unlock()
		}
	}
	return time.Since(start)
}

// fitTerminals resizes each terminal, its texture and its PTY to where the
// pane is heading, so the program inside redraws once, at the start of a
// layout change, and never while it is moving. It reports whether a
// resize had to wait for ptyResizeInterval, in which case it needs
// another frame.
func (c *Client) fitTerminals(now time.Time) (waiting bool) {
	for _, p := range c.panes {
		if p.closing || p.departing {
			continue
		}
		cols, rows := c.cellsFor(p.W.Target(), p.H.Target())
		if cols == p.Cols && rows == p.Rows {
			continue
		}
		if now.Sub(p.lastResizeAt) < ptyResizeInterval {
			waiting = true
			continue
		}
		p.lastResizeAt = now
		p.Cols, p.Rows = cols, rows
		p.Term.Resize(cols, rows)
		p.Texture.Resize(cols, rows)
		p.Dirty = true
		pw, ph := p.Texture.CellSize()
		if err := c.conn.Resize(p.ID, cols, rows, int(pw*float64(cols)), int(ph*float64(rows))); err != nil {
			_ = err // the connection is gone; see handleDisconnect
		}
	}
	return waiting
}

// finishPanes drops closed panes and lands departed ones once they are
// invisible.
func (c *Client) finishPanes() {
	for id, p := range c.panes {
		switch {
		case p.closing && p.faded():
			p.Term.Close()
			delete(c.panes, id)
		case p.departing && p.faded():
			c.land(p)
		}
	}
}

func (c *Client) dispatch(a Action) {
	switch a {
	case ActionNewPane:
		c.ActionNewPane()
	case ActionClosePane:
		c.ActionClosePane()
	case ActionFocusLeft:
		c.ActionFocusDir(layout.Left)
	case ActionFocusDown:
		c.ActionFocusDir(layout.Down)
	case ActionFocusUp:
		c.ActionFocusDir(layout.Up)
	case ActionFocusRight:
		c.ActionFocusDir(layout.Right)
	case ActionSwapLeft:
		c.ActionSwapDir(layout.Left)
	case ActionSwapDown:
		c.ActionSwapDir(layout.Down)
	case ActionSwapUp:
		c.ActionSwapDir(layout.Up)
	case ActionSwapRight:
		c.ActionSwapDir(layout.Right)
	case ActionGrowLeft:
		c.ActionGrow(layout.Left)
	case ActionGrowDown:
		c.ActionGrow(layout.Down)
	case ActionGrowUp:
		c.ActionGrow(layout.Up)
	case ActionGrowRight:
		c.ActionGrow(layout.Right)
	case ActionToggleZoom:
		c.ActionToggleZoom()
	case ActionDetach, ActionQuit:
		c.ActionDetach()
	case ActionToggleHUD:
		c.toggleHUDRequested = true
	case ActionCopy:
		c.copyRequested = true
	case ActionPaste:
		c.pasteRequested = true
	default:
		if n, ok := a.WorkspaceNumber(); ok {
			c.ActionSwitchWorkspace(n)
		} else if n, ok := a.MoveToWorkspaceNumber(); ok {
			c.ActionMoveToWorkspace(n)
		}
	}
}

// pollTextAndKeyInput reads this frame's keyboard input and forwards it
// to the focused pane, skipping anything consumed as a Cmd-shortcut. It
// reports whether a held key is due to repeat.
func (c *Client) pollTextAndKeyInput(now time.Time) (repeating bool) {
	if ebiten.IsKeyPressed(ebiten.KeyMeta) || !ebiten.IsFocused() {
		c.repeat.stop()
		return false // all Cmd-held input this frame was (or should be) a shortcut
	}
	mods := input.Modifiers{
		Shift: ebiten.IsKeyPressed(ebiten.KeyShift),
		Ctrl:  ebiten.IsKeyPressed(ebiten.KeyControl),
		Alt:   ebiten.IsKeyPressed(ebiten.KeyAlt),
	}

	// Ctrl/Alt combos encode from the physical key, not IME text.
	pressed := justPressed(specialKeyMap)
	var text []rune
	if mods.Ctrl || mods.Alt {
		pressed = append(pressed, justPressed(letterKeyRunes)...)
	} else {
		text = ebiten.AppendInputChars(nil)
		if _, special := specialKeyMap[c.repeat.key]; len(text) > 0 || !special {
			c.repeat.stop() // text repeats by itself
		}
	}
	c.sendKeys(c.repeat.poll(now, pressed, ebiten.IsKeyPressed, platform.KeyRepeat), text, mods)
	return c.repeat.active
}

// sendKeys sends one frame's keys. Their order within a frame is unknown,
// but Enter and Tab almost always end what was typed with them.
func (c *Client) sendKeys(keys []ebiten.Key, text []rune, mods input.Modifiers) {
	var last []input.Key
	for _, k := range keys {
		special, ok := specialKeyMap[k]
		switch {
		case !ok:
			c.SendKey(input.KeyNone, letterKeyRunes[k], mods)
		case special == input.KeyEnter || special == input.KeyTab:
			last = append(last, special)
		default:
			c.SendKey(special, 0, mods)
		}
	}
	for _, r := range text {
		c.SendKey(input.KeyNone, r, input.Modifiers{})
	}
	for _, k := range last {
		c.SendKey(k, 0, mods)
	}
}
