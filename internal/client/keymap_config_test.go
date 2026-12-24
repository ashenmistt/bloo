package client

import (
	"testing"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/config"
)

func TestParseChord(t *testing.T) {
	cases := []struct {
		in      string
		wantOK  bool
		want    chord
		comment string
	}{
		{"cmd+enter", true, chord{key: ebiten.KeyEnter}, "cmd is implied/ignored"},
		{"enter", true, chord{key: ebiten.KeyEnter}, "cmd is optional"},
		{"shift+h", true, chord{key: ebiten.KeyH, shift: true}, ""},
		{"cmd+shift+ctrl+l", true, chord{key: ebiten.KeyL, shift: true, ctrl: true}, "order-independent"},
		{"control+j", true, chord{key: ebiten.KeyJ, ctrl: true}, "control is an alias for ctrl"},
		{"cmd+shift+h+j", false, chord{}, "two key tokens is invalid"},
		{"cmd+shift", false, chord{}, "no key token at all is invalid"},
		{"cmd+xyz", false, chord{}, "unknown key name"},
		{"1", true, chord{key: ebiten.Key1}, "digit keys parse"},
	}
	for _, c := range cases {
		got, ok := parseChord(c.in)
		if ok != c.wantOK {
			t.Errorf("parseChord(%q) ok = %v, want %v (%s)", c.in, ok, c.wantOK, c.comment)
			continue
		}
		if ok && got != c.want {
			t.Errorf("parseChord(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestMergeKeybindsOverridesAndPreservesRepeatable(t *testing.T) {
	cfg := config.Default()
	cfg.Keybinds["new_pane"] = "cmd+shift+n"

	merged := mergeKeybinds(cfg)

	chords := merged[ActionNewPane]
	if len(chords) != 1 {
		t.Fatalf("ActionNewPane chords = %v, want exactly 1 after override", chords)
	}
	got := chords[0]
	if got.key != ebiten.KeyN || !got.shift {
		t.Fatalf("ActionNewPane override = %+v, want key=N shift=true", got)
	}
	if !got.repeatable {
		t.Fatal("override should have inherited repeatable=true from the built-in new_pane default")
	}

	// An action nobody touched keeps its full built-in alias list.
	if len(merged[ActionFocusLeft]) != len(defaultChords[ActionFocusLeft]) {
		t.Fatalf("ActionFocusLeft chords changed without an override: got %v, want %v",
			merged[ActionFocusLeft], defaultChords[ActionFocusLeft])
	}
}

func TestMergeKeybindsIgnoresBadEntries(t *testing.T) {
	cfg := config.Default()
	cfg.Keybinds["not_a_real_action"] = "cmd+z"
	cfg.Keybinds["copy"] = "not a real chord either"

	merged := mergeKeybinds(cfg) // must not panic

	if len(merged[ActionCopy]) != len(defaultChords[ActionCopy]) {
		t.Fatalf("ActionCopy should have kept its default after an unparseable override, got %v", merged[ActionCopy])
	}
}

func TestMergeKeybindsNilConfigReturnsDefaults(t *testing.T) {
	merged := mergeKeybinds(nil)
	if len(merged) != len(defaultChords) {
		t.Fatalf("mergeKeybinds(nil) returned %d actions, want %d", len(merged), len(defaultChords))
	}
}
