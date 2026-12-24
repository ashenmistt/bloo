package client

import (
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"

	"bloo/internal/config"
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
	// chords is this Dispatcher's live bind table: defaultChords with
	// any cfg.Keybinds overrides from config applied on top (see
	// mergeKeybinds in keymap_config.go). An action can have more than
	// one chord (e.g. ActionFocusLeft fires on both plain and
	// Cmd+Shift+H), which is why this isn't just map[Action]chord.
	chords map[Action][]chord
}

func NewDispatcher(cfg *config.Config) *Dispatcher {
	return &Dispatcher{repeats: make(map[Action]*repeatState), chords: mergeKeybinds(cfg)}
}

type chord struct {
	key         ebiten.Key
	shift, ctrl bool
	repeatable  bool
}

// defaultChords is Bloo's built-in bind table. Config overrides
// (mergeKeybinds, keymap_config.go) replace an action's whole alias list
// with a single user-specified chord, so this is the only place
// aliases/defaults need to be kept consistent.
//
// ActionQuit intentionally has no chord here: per spec, Quit lives only
// in the native app menu now (see cmd/bloo's menu setup) with no
// keyboard shortcut — Cmd+Q is ActionClosePane's second alias instead.
// ActionSwapLeft/Down/Up/Right moved from plain Cmd+Shift+H/J/K/L
// (pre-this-change) to Cmd+Ctrl+Shift+H/J/K/L, because Cmd+Shift+H/J/K/L
// is now spoken for by focus-by-position (ActionFocusLeft/etc's second
// alias) — the same relationship Grow already has to the plain
// Cmd+H/J/K/L focus binding, just with Shift added on top.
var defaultChords = map[Action][]chord{
	ActionNewPane:    {{key: ebiten.KeyEnter, repeatable: true}},
	ActionClosePane:  {{key: ebiten.KeyW}, {key: ebiten.KeyQ}},
	ActionFocusLeft:  {{key: ebiten.KeyH}, {key: ebiten.KeyH, shift: true}},
	ActionFocusDown:  {{key: ebiten.KeyJ}, {key: ebiten.KeyJ, shift: true}},
	ActionFocusUp:    {{key: ebiten.KeyK}, {key: ebiten.KeyK, shift: true}},
	ActionFocusRight: {{key: ebiten.KeyL}, {key: ebiten.KeyL, shift: true}},
	ActionSwapLeft:   {{key: ebiten.KeyH, shift: true, ctrl: true}},
	ActionSwapDown:   {{key: ebiten.KeyJ, shift: true, ctrl: true}},
	ActionSwapUp:     {{key: ebiten.KeyK, shift: true, ctrl: true}},
	ActionSwapRight:  {{key: ebiten.KeyL, shift: true, ctrl: true}},
	ActionGrowLeft:   {{key: ebiten.KeyH, ctrl: true, repeatable: true}},
	ActionGrowDown:   {{key: ebiten.KeyJ, ctrl: true, repeatable: true}},
	ActionGrowUp:     {{key: ebiten.KeyK, ctrl: true, repeatable: true}},
	ActionGrowRight:  {{key: ebiten.KeyL, ctrl: true, repeatable: true}},
	ActionToggleZoom: {{key: ebiten.KeyF}},
	ActionCopy:       {{key: ebiten.KeyC}},
	ActionPaste:      {{key: ebiten.KeyV}},
	ActionDetach:     {{key: ebiten.KeyD}},
	ActionToggleHUD:  {{key: ebiten.KeyP, shift: true}},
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

	// An action can have more than one chord (aliases distinguished by
	// modifier, e.g. Focus's plain vs Cmd+Shift variant, or by key, e.g.
	// Close's W and Q); scan every alias whose modifiers match, and fire
	// (hence record the action) at most once per action per frame even
	// if more than one alias happens to match. This is only safe because
	// no action both has multiple aliases and is repeatable — see
	// defaultChords — otherwise d.repeats (keyed by Action, not by
	// which specific chord fired it) could get confused between aliases.
	for action, chords := range d.chords {
		fired := false
		for _, ch := range chords {
			if ch.shift != shift || ch.ctrl != ctrl {
				continue
			}
			if d.fire(action, ch.key, ch.repeatable, now) {
				fired = true
				break
			}
		}
		if fired {
			actions = append(actions, action)
		}
	}
	// Arrow keys mirror H/J/K/L for focus movement (no shift/ctrl combos
	// needed for arrows per the spec table) — specifically each action's
	// plain (no-modifier) chord, ignoring any shift/ctrl alias.
	if !shift && !ctrl {
		for arrow, hjkl := range arrowEquivalents {
			if inpututil.IsKeyJustPressed(arrow) {
				for action, chords := range d.chords {
					for _, ch := range chords {
						if ch.key == hjkl && !ch.shift && !ch.ctrl {
							actions = append(actions, action)
							break
						}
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
