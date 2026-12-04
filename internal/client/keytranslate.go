package client

import (
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"

	"glide-go/internal/input"
)

var specialKeyMap = map[ebiten.Key]input.Key{
	ebiten.KeyEnter:      input.KeyEnter,
	ebiten.KeyTab:        input.KeyTab,
	ebiten.KeyBackspace:  input.KeyBackspace,
	ebiten.KeyEscape:     input.KeyEscape,
	ebiten.KeyArrowUp:    input.KeyUp,
	ebiten.KeyArrowDown:  input.KeyDown,
	ebiten.KeyArrowLeft:  input.KeyLeft,
	ebiten.KeyArrowRight: input.KeyRight,
	ebiten.KeyHome:       input.KeyHome,
	ebiten.KeyEnd:        input.KeyEnd,
	ebiten.KeyPageUp:     input.KeyPageUp,
	ebiten.KeyPageDown:   input.KeyPageDown,
	ebiten.KeyInsert:     input.KeyInsert,
	ebiten.KeyDelete:     input.KeyDelete,
	ebiten.KeyF1:         input.KeyF1,
	ebiten.KeyF2:         input.KeyF2,
	ebiten.KeyF3:         input.KeyF3,
	ebiten.KeyF4:         input.KeyF4,
	ebiten.KeyF5:         input.KeyF5,
	ebiten.KeyF6:         input.KeyF6,
	ebiten.KeyF7:         input.KeyF7,
	ebiten.KeyF8:         input.KeyF8,
	ebiten.KeyF9:         input.KeyF9,
	ebiten.KeyF10:        input.KeyF10,
	ebiten.KeyF11:        input.KeyF11,
	ebiten.KeyF12:        input.KeyF12,
}

func specialKeysJustPressed() []input.Key {
	var out []input.Key
	for ek, ik := range specialKeyMap {
		if inpututil.IsKeyJustPressed(ek) {
			out = append(out, ik)
		}
	}
	return out
}

// letterKeyRunes maps the physical US-layout letter/digit/punctuation
// keys to their base rune, for encoding Ctrl/Alt combos (which must
// come from the physical key, not locale/IME text — see
// internal/input's EncodeKey doc).
var letterKeyRunes = map[ebiten.Key]rune{
	ebiten.KeyA: 'a', ebiten.KeyB: 'b', ebiten.KeyC: 'c', ebiten.KeyD: 'd',
	ebiten.KeyE: 'e', ebiten.KeyF: 'f', ebiten.KeyG: 'g', ebiten.KeyH: 'h',
	ebiten.KeyI: 'i', ebiten.KeyJ: 'j', ebiten.KeyK: 'k', ebiten.KeyL: 'l',
	ebiten.KeyM: 'm', ebiten.KeyN: 'n', ebiten.KeyO: 'o', ebiten.KeyP: 'p',
	ebiten.KeyQ: 'q', ebiten.KeyR: 'r', ebiten.KeyS: 's', ebiten.KeyT: 't',
	ebiten.KeyU: 'u', ebiten.KeyV: 'v', ebiten.KeyW: 'w', ebiten.KeyX: 'x',
	ebiten.KeyY: 'y', ebiten.KeyZ: 'z',
	ebiten.Key0: '0', ebiten.Key1: '1', ebiten.Key2: '2', ebiten.Key3: '3',
	ebiten.Key4: '4', ebiten.Key5: '5', ebiten.Key6: '6', ebiten.Key7: '7',
	ebiten.Key8: '8', ebiten.Key9: '9',
	ebiten.KeySpace:        ' ',
	ebiten.KeyBracketLeft:  '[',
	ebiten.KeyBracketRight: ']',
	ebiten.KeyBackslash:    '\\',
	ebiten.KeyMinus:        '-',
	ebiten.KeySlash:        '/',
}

func ctrlAltRunesJustPressed() []rune {
	var out []rune
	for ek, r := range letterKeyRunes {
		if inpututil.IsKeyJustPressed(ek) {
			out = append(out, r)
		}
	}
	return out
}
