package client

import (
	"fmt"
	"log"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/config"
)

// actionNames maps Config.Keybinds' string keys to the Action they
// override, matching config.go's own doc comment example ("new_pane" ->
// "cmd+enter"). ActionQuit is included even though it has no default
// chord (see keymap.go): a user who really wants a Quit shortcut back
// can still bind one via config.
var actionNames = map[string]Action{
	"new_pane":    ActionNewPane,
	"close_pane":  ActionClosePane,
	"focus_left":  ActionFocusLeft,
	"focus_down":  ActionFocusDown,
	"focus_up":    ActionFocusUp,
	"focus_right": ActionFocusRight,
	"swap_left":   ActionSwapLeft,
	"swap_down":   ActionSwapDown,
	"swap_up":     ActionSwapUp,
	"swap_right":  ActionSwapRight,
	"grow_left":   ActionGrowLeft,
	"grow_down":   ActionGrowDown,
	"grow_up":     ActionGrowUp,
	"grow_right":  ActionGrowRight,
	"toggle_zoom": ActionToggleZoom,
	"copy":        ActionCopy,
	"paste":       ActionPaste,
	"detach":      ActionDetach,
	"toggle_hud":  ActionToggleHUD,
	"quit":        ActionQuit,
}

// keyByName covers every key defaultChords actually uses, plus digits
// and a handful of other keys a user might reasonably reach for.
var keyByName = buildKeyByName()

func buildKeyByName() map[string]ebiten.Key {
	m := map[string]ebiten.Key{
		"enter": ebiten.KeyEnter, "return": ebiten.KeyEnter,
		"space": ebiten.KeySpace, "tab": ebiten.KeyTab,
		"escape": ebiten.KeyEscape, "esc": ebiten.KeyEscape,
	}
	for r := 'a'; r <= 'z'; r++ {
		m[string(r)] = ebiten.KeyA + ebiten.Key(r-'a')
	}
	for d := 1; d <= 9; d++ {
		m[fmt.Sprint(d)] = workspaceKeyForDigit(d)
	}
	return m
}

// parseChord parses a chord string like "cmd+shift+h" into a chord.
// "cmd"/"command"/"super" is accepted but not required — every bind
// Poll fires already implies Cmd is held — so "shift+h" and
// "cmd+shift+h" parse identically.
func parseChord(s string) (chord, bool) {
	var ch chord
	keyName := ""
	for _, part := range strings.Split(s, "+") {
		part = strings.ToLower(strings.TrimSpace(part))
		switch part {
		case "":
			// stray separator, e.g. a trailing "+"; ignore
		case "cmd", "command", "super":
			// implied; see Dispatcher.Poll
		case "shift":
			ch.shift = true
		case "ctrl", "control":
			ch.ctrl = true
		default:
			if keyName != "" {
				return chord{}, false // more than one non-modifier token
			}
			keyName = part
		}
	}
	key, ok := keyByName[keyName]
	if !ok {
		return chord{}, false
	}
	ch.key = key
	return ch, true
}

// mergeKeybinds builds a Dispatcher's live chord table: a copy of
// defaultChords with any cfg.Keybinds overrides applied on top. An
// override replaces the action's entire alias list with the single
// parsed chord — e.g. overriding focus_left drops its built-in
// Cmd+Shift+H alias along with its plain Cmd+H default, since the user
// said what they want it bound to. repeatable carries over from the
// action's own built-in default (if any), so e.g. an overridden
// "cmd+enter" for new_pane still auto-repeats like the original.
//
// This is a snapshot taken once, at Dispatcher construction: like
// Font.Size (see Client.rescale's doc comment), keybinds don't
// currently hot-reload from a live config file edit.
func mergeKeybinds(cfg *config.Config) map[Action][]chord {
	merged := make(map[Action][]chord, len(defaultChords))
	for action, chords := range defaultChords {
		cp := make([]chord, len(chords))
		copy(cp, chords)
		merged[action] = cp
	}
	if cfg == nil {
		return merged
	}
	for name, chordStr := range cfg.Keybinds {
		action, ok := actionNames[name]
		if !ok {
			log.Printf("bloo: config: unknown keybind action %q, ignoring", name)
			continue
		}
		ch, ok := parseChord(chordStr)
		if !ok {
			log.Printf("bloo: config: unparseable keybind %q for %q, ignoring", chordStr, name)
			continue
		}
		if existing := defaultChords[action]; len(existing) > 0 {
			ch.repeatable = existing[0].repeatable
		}
		merged[action] = []chord{ch}
	}
	return merged
}
