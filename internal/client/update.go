package client

import (
	"math"
	"time"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/input"
	"bloo/internal/layout"
)

// Update advances one frame of client-side state: animations, settled
// resizes, dispatcher actions, and keyboard/text input to the focused
// pane. It reports whether anything is still animating (the caller uses
// this to decide whether to keep driving frames or go idle).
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

func (c *Client) Update(dt time.Duration) (stillAnimating bool) {
	now := time.Now()

	for _, action := range c.dispatcher.Poll(now) {
		c.dispatch(action)
	}

	c.pollTextAndKeyInput()

	c.drainControlQueue()
	c.drainOutputQueue()
	c.lastParseTime = c.parsePanes(parseBudget)
	if c.pendingOutputRemains() {
		// A firehose pane (e.g. `cat hugefile`) exhausted this frame's
		// parse budget: keep driving frames so the rest gets consumed,
		// instead of going idle with a backlog still queued.
		stillAnimating = true
	}

	dtSec := dt.Seconds()
	for _, p := range c.panes {
		p.X.Advance(dtSec)
		p.Y.Advance(dtSec)
		p.W.Advance(dtSec)
		p.H.Advance(dtSec)
		p.Opacity.Advance(dtSec)
		p.Scale.Advance(dtSec)
		p.BorderFocus.Advance(dtSec)
		p.PulseGlow.Advance(dtSec)
		p.SyncCursorTarget()
		p.CursorX.Advance(dtSec)
		p.CursorY.Advance(dtSec)
		p.recordCursorTrailSample(dtSec)

		if !p.X.Done() || !p.Y.Done() || !p.W.Done() || !p.H.Done() ||
			!p.Opacity.Done() || !p.Scale.Done() || !p.BorderFocus.Done() ||
			!p.PulseGlow.Done() || !p.CursorX.Done() || !p.CursorY.Done() ||
			len(p.CursorTrail) > 0 {
			// CursorTrail has its own check: recordCursorTrailSample only
			// ages/prunes samples when Update runs, and Update only keeps
			// running while something here is still "animating" — so a
			// trail with unexpired samples must itself count as
			// animating, or the app can go idle (cmd/bloo's
			// FPSModeVsyncOffMinimum really does stop the render loop,
			// not just throttle it) with 1-2 samples still mid-fade,
			// freezing that frame on screen until the next keypress
			// forces a redraw instead of the trail fading out on its own.
			stillAnimating = true
		}
	}

	// The border gradient's angle is derived from wall-clock time, not
	// accumulated per-frame dt: it needs to read correctly however
	// irregularly frames arrive (including right after an idle gap),
	// and — deliberately — does NOT force continuous rendering just to
	// keep it spinning. The spec's "~0% CPU when idle" is a hard
	// requirement; a purely cosmetic rotating border is not worth
	// keeping the display link alive for. It animates smoothly whenever
	// the app is already rendering for some other reason, and simply
	// holds its angle during true idle.
	c.borderAngle = math.Mod(time.Since(c.startedAt).Seconds()*2*math.Pi/max(c.cfg.Border.RotationSeconds, 0.001), 2*math.Pi)

	c.settleResizes()
	c.reapClosedPanes()

	if c.transition != nil {
		c.transition.progress.Advance(dtSec)
		stillAnimating = true
		if c.transition.progress.Done() {
			c.transition = nil
		}
	}

	return stillAnimating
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
		data := p.takeInbox()
		if len(data) == 0 {
			continue
		}
		offset := 0
		for offset < len(data) {
			end := min(offset+parseChunkSize, len(data))
			p.Feed(data[offset:end])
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
			p.inboxMu.Unlock()
		}
	}
	return time.Since(start)
}

// settleResizes implements the spec's animation/resize rule: keep the
// terminal at its old cols x rows while animating, and only send one
// Resize once the pane's rect animation has fully settled.
func (c *Client) settleResizes() {
	for _, p := range c.panes {
		if !p.RectSettled() {
			continue
		}
		pad := 2 * c.cfg.Font.InnerPadding * c.scale
		cols, rows := p.TargetCellSize(pad, pad)
		if cols == p.Cols && rows == p.Rows {
			continue
		}
		p.Cols, p.Rows = cols, rows
		p.Term.Resize(cols, rows)
		p.Texture.Resize(cols, rows)
		p.Dirty = true
		pw, ph := p.Texture.CellSize()
		if err := c.conn.Resize(p.ID, cols, rows, int(pw*float64(cols)), int(ph*float64(rows))); err != nil {
			_ = err // best-effort; a dropped resize just means a stale cols/rows until next settle
		}
	}
}

// reapClosedPanes finishes removing panes whose close-fade animation
// has finished (see removePaneFromTree, which starts the fade and the
// tree removal immediately, optimistically, without waiting on the
// server's PaneExited).
func (c *Client) reapClosedPanes() {
	for id := range c.closing {
		p, ok := c.panes[id]
		if !ok {
			delete(c.closing, id)
			continue
		}
		if p.Opacity.Done() && p.Opacity.Value() <= 0.01 {
			p.Term.Close()
			delete(c.panes, id)
			delete(c.closing, id)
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
// to the focused pane, skipping anything consumed as a Cmd-shortcut.
func (c *Client) pollTextAndKeyInput() {
	if ebiten.IsKeyPressed(ebiten.KeyMeta) {
		return // all Cmd-held input this frame was (or should be) a shortcut
	}
	mods := input.Modifiers{
		Shift: ebiten.IsKeyPressed(ebiten.KeyShift),
		Ctrl:  ebiten.IsKeyPressed(ebiten.KeyControl),
		Alt:   ebiten.IsKeyPressed(ebiten.KeyAlt),
	}

	for _, k := range specialKeysJustPressed() {
		c.SendKey(k, 0, mods)
	}

	if mods.Ctrl || mods.Alt {
		// Ctrl/Alt combos encode from the physical key, not IME text.
		for _, r := range ctrlAltRunesJustPressed() {
			c.SendKey(input.KeyNone, r, mods)
		}
		return
	}

	runes := ebiten.AppendInputChars(nil)
	for _, r := range runes {
		c.SendKey(input.KeyNone, r, input.Modifiers{})
	}
}
