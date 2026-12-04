package client

import (
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
)

type Action int

const (
	ActionNone Action = iota
	ActionNewPane
	ActionClosePane
	ActionFocusLeft
	ActionFocusDown
	ActionFocusUp
	ActionFocusRight
	ActionSwapLeft
	ActionSwapDown
	ActionSwapUp
	ActionSwapRight
	ActionGrowLeft
	ActionGrowDown
	ActionGrowUp
	ActionGrowRight
	ActionToggleZoom
	ActionCopy
	ActionPaste
	ActionDetach
	ActionToggleHUD
	ActionQuit
	// ActionWorkspace1..9 and ActionMoveToWorkspace1..9 are computed, see below.
)

const (
	actionWorkspaceBase       = 1000 // ActionWorkspace1 == actionWorkspaceBase+1
	actionMoveToWorkspaceBase = 2000
)

func ActionWorkspace(n int) Action       { return Action(actionWorkspaceBase + n) }
func ActionMoveToWorkspace(n int) Action { return Action(actionMoveToWorkspaceBase + n) }

// WorkspaceNumber returns (n, true) if a is a workspace-switch action.
func (a Action) WorkspaceNumber() (int, bool) {
	if int(a) > actionWorkspaceBase && int(a) <= actionWorkspaceBase+9 {
		return int(a) - actionWorkspaceBase, true
	}
	return 0, false
}

// MoveToWorkspaceNumber returns (n, true) if a is a move-pane-to-workspace action.
func (a Action) MoveToWorkspaceNumber() (int, bool) {
	if int(a) > actionMoveToWorkspaceBase && int(a) <= actionMoveToWorkspaceBase+9 {
		return int(a) - actionMoveToWorkspaceBase, true
	}
	return 0, false
}

// repeatState implements OS-style key-repeat for actions that make
// sense to fire continuously while held (per the acceptance test:
// "Open 8 panes rapidly with Cmd+Enter held down").
type repeatState struct {
	heldSince time.Time
	lastFire  time.Time
	firing    bool
}

const (
	repeatInitialDelay = 350 * time.Millisecond
	repeatInterval     = 120 * time.Millisecond
)

// Dispatcher turns the current keyboard state into this frame's list of
// actions. It is deliberately stateless input -> Action; Client decides
// what each Action does.
type Dispatcher struct {
	repeats map[Action]*repeatState
}

func NewDispatcher() *Dispatcher {
	return &Dispatcher{repeats: make(map[Action]*repeatState)}
}

type chord struct {
	key         ebiten.Key
	shift, ctrl bool
	repeatable  bool
}

var defaultChords = map[Action]chord{
	ActionNewPane:    {key: ebiten.KeyEnter, repeatable: true},
	ActionClosePane:  {key: ebiten.KeyW},
	ActionFocusLeft:  {key: ebiten.KeyH},
	ActionFocusDown:  {key: ebiten.KeyJ},
	ActionFocusUp:    {key: ebiten.KeyK},
	ActionFocusRight: {key: ebiten.KeyL},
	ActionSwapLeft:   {key: ebiten.KeyH, shift: true},
	ActionSwapDown:   {key: ebiten.KeyJ, shift: true},
	ActionSwapUp:     {key: ebiten.KeyK, shift: true},
	ActionSwapRight:  {key: ebiten.KeyL, shift: true},
	ActionGrowLeft:   {key: ebiten.KeyH, ctrl: true, repeatable: true},
	ActionGrowDown:   {key: ebiten.KeyJ, ctrl: true, repeatable: true},
	ActionGrowUp:     {key: ebiten.KeyK, ctrl: true, repeatable: true},
	ActionGrowRight:  {key: ebiten.KeyL, ctrl: true, repeatable: true},
	ActionToggleZoom: {key: ebiten.KeyF},
	ActionCopy:       {key: ebiten.KeyC},
	ActionPaste:      {key: ebiten.KeyV},
	ActionDetach:     {key: ebiten.KeyD},
	ActionToggleHUD:  {key: ebiten.KeyP, shift: true},
	ActionQuit:       {key: ebiten.KeyQ},
}

var arrowEquivalents = map[ebiten.Key]ebiten.Key{
	ebiten.KeyArrowLeft:  ebiten.KeyH,
	ebiten.KeyArrowDown:  ebiten.KeyJ,
	ebiten.KeyArrowUp:    ebiten.KeyK,
	ebiten.KeyArrowRight: ebiten.KeyL,
}

func workspaceKeyForDigit(n int) ebiten.Key {
	return ebiten.Key1 + ebiten.Key(n-1)
}

// Poll returns the actions that should fire this frame. Cmd (KeyMeta)
// must be held for everything here, matching the spec: "Cmd is the
// modifier ... so Ctrl combos pass through to the shell untouched."
func (d *Dispatcher) Poll(now time.Time) []Action {
	if !ebiten.IsKeyPressed(ebiten.KeyMeta) {
		return nil
	}
	shift := ebiten.IsKeyPressed(ebiten.KeyShift)
	ctrl := ebiten.IsKeyPressed(ebiten.KeyControl)

	var actions []Action

	for action, ch := range defaultChords {
		if ch.shift != shift || ch.ctrl != ctrl {
			continue
		}
		if d.fire(action, ch.key, ch.repeatable, now) {
			actions = append(actions, action)
		}
	}
	// Arrow keys mirror H/J/K/L for focus movement (no shift/ctrl combos
	// needed for arrows per the spec table).
	if !shift && !ctrl {
		for arrow, hjkl := range arrowEquivalents {
			if inpututil.IsKeyJustPressed(arrow) {
				for action, ch := range defaultChords {
					if ch.key == hjkl && !ch.shift && !ch.ctrl {
						actions = append(actions, action)
					}
				}
			}
		}
	}

	for n := 1; n <= 9; n++ {
		if inpututil.IsKeyJustPressed(workspaceKeyForDigit(n)) {
			if shift {
				actions = append(actions, ActionMoveToWorkspace(n))
			} else {
				actions = append(actions, ActionWorkspace(n))
			}
		}
	}

	return actions
}

func (d *Dispatcher) fire(action Action, key ebiten.Key, repeatable bool, now time.Time) bool {
	justPressed := inpututil.IsKeyJustPressed(key)
	if justPressed {
		d.repeats[action] = &repeatState{heldSince: now, lastFire: now, firing: false}
		return true
	}
	if !repeatable || !ebiten.IsKeyPressed(key) {
		delete(d.repeats, action)
		return false
	}
	st, ok := d.repeats[action]
	if !ok {
		return false
	}
	if now.Sub(st.heldSince) < repeatInitialDelay {
		return false
	}
	if now.Sub(st.lastFire) < repeatInterval {
		return false
	}
	st.lastFire = now
	return true
}
