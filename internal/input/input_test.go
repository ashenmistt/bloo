package input

import (
	"bytes"
	"testing"
)

func TestCtrlLetterCodes(t *testing.T) {
	cases := map[rune]byte{
		'a': 1, 'A': 1,
		'c': 3,
		'z': 26,
	}
	for r, want := range cases {
		got, ok := EncodeKey(KeyNone, r, Modifiers{Ctrl: true}, EncodeOptions{})
		if !ok || len(got) != 1 || got[0] != want {
			t.Fatalf("Ctrl+%q = %v, want [%d]", r, got, want)
		}
	}
}

func TestCtrlPunctuation(t *testing.T) {
	cases := map[rune]byte{
		' ':  0x00,
		'[':  0x1B,
		'\\': 0x1C,
		']':  0x1D,
		'^':  0x1E,
		'_':  0x1F,
		'?':  0x7F,
	}
	for r, want := range cases {
		got, ok := EncodeKey(KeyNone, r, Modifiers{Ctrl: true}, EncodeOptions{})
		if !ok || len(got) != 1 || got[0] != want {
			t.Fatalf("Ctrl+%q = %v, want [%#x]", r, got, want)
		}
	}
}

func TestPlainRunePassesThrough(t *testing.T) {
	got, ok := EncodeKey(KeyNone, 'x', Modifiers{}, EncodeOptions{})
	if !ok || string(got) != "x" {
		t.Fatalf("plain 'x' = %q", got)
	}
	// Unicode must pass through untouched too (CJK, emoji).
	got, ok = EncodeKey(KeyNone, '日', Modifiers{}, EncodeOptions{})
	if !ok || string(got) != "日" {
		t.Fatalf("plain CJK rune = %q", got)
	}
}

func TestAltPrefixesEscape(t *testing.T) {
	got, ok := EncodeKey(KeyNone, 'x', Modifiers{Alt: true}, EncodeOptions{})
	if !ok || !bytes.Equal(got, []byte{0x1B, 'x'}) {
		t.Fatalf("Alt+x = %v, want [ESC x]", got)
	}
}

func TestEnterTabBackspaceEscape(t *testing.T) {
	check := func(key Key, want []byte) {
		got, ok := EncodeKey(key, 0, Modifiers{}, EncodeOptions{})
		if !ok || !bytes.Equal(got, want) {
			t.Fatalf("key %v = %v, want %v", key, got, want)
		}
	}
	check(KeyEnter, []byte{'\r'})
	check(KeyTab, []byte{'\t'})
	check(KeyBackspace, []byte{0x7F})
	check(KeyEscape, []byte{0x1B})
}

func TestArrowKeysNormalMode(t *testing.T) {
	up, _ := EncodeKey(KeyUp, 0, Modifiers{}, EncodeOptions{ApplicationCursorKeys: false})
	if !bytes.Equal(up, []byte("\x1b[A")) {
		t.Fatalf("Up (normal) = %q", up)
	}
}

func TestArrowKeysApplicationMode(t *testing.T) {
	up, _ := EncodeKey(KeyUp, 0, Modifiers{}, EncodeOptions{ApplicationCursorKeys: true})
	if !bytes.Equal(up, []byte("\x1bOA")) {
		t.Fatalf("Up (application) = %q", up)
	}
}

func TestArrowKeysWithModifier(t *testing.T) {
	// Ctrl+Right is a very common fzf/shell binding (jump word).
	right, _ := EncodeKey(KeyRight, 0, Modifiers{Ctrl: true}, EncodeOptions{})
	if !bytes.Equal(right, []byte("\x1b[1;5C")) {
		t.Fatalf("Ctrl+Right = %q, want ESC[1;5C", right)
	}
}

func TestPageUpDownAndDelete(t *testing.T) {
	pu, _ := EncodeKey(KeyPageUp, 0, Modifiers{}, EncodeOptions{})
	if !bytes.Equal(pu, []byte("\x1b[5~")) {
		t.Fatalf("PageUp = %q", pu)
	}
	del, _ := EncodeKey(KeyDelete, 0, Modifiers{}, EncodeOptions{})
	if !bytes.Equal(del, []byte("\x1b[3~")) {
		t.Fatalf("Delete = %q", del)
	}
}

func TestFunctionKeys(t *testing.T) {
	f1, _ := EncodeKey(KeyF1, 0, Modifiers{}, EncodeOptions{})
	if !bytes.Equal(f1, []byte("\x1bOP")) {
		t.Fatalf("F1 = %q", f1)
	}
	f5, _ := EncodeKey(KeyF5, 0, Modifiers{}, EncodeOptions{})
	if !bytes.Equal(f5, []byte("\x1b[15~")) {
		t.Fatalf("F5 = %q", f5)
	}
}

func TestUnrecognizedKeyNotOk(t *testing.T) {
	if _, ok := EncodeKey(KeyNone, 0, Modifiers{}, EncodeOptions{}); ok {
		t.Fatal("expected ok=false for no rune and KeyNone")
	}
}

func TestMouseOffReturnsFalse(t *testing.T) {
	if _, ok := EncodeMouse(MouseOff, MousePress, MouseLeft, 1, 1, Modifiers{}); ok {
		t.Fatal("expected ok=false when mouse mode is off")
	}
}

func TestMouseSGRPressAndRelease(t *testing.T) {
	press, ok := EncodeMouse(MouseSGR, MousePress, MouseLeft, 10, 5, Modifiers{})
	if !ok || string(press) != "\x1b[<0;10;5M" {
		t.Fatalf("SGR press = %q", press)
	}
	release, ok := EncodeMouse(MouseSGR, MouseRelease, MouseLeft, 10, 5, Modifiers{})
	if !ok || string(release) != "\x1b[<0;10;5m" {
		t.Fatalf("SGR release = %q", release)
	}
}

func TestMouseSGRWheel(t *testing.T) {
	up, ok := EncodeMouse(MouseSGR, MouseWheel, MouseWheelUp, 3, 4, Modifiers{})
	if !ok || string(up) != "\x1b[<64;3;4M" {
		t.Fatalf("wheel up = %q", up)
	}
}

func TestMouseX10Encoding(t *testing.T) {
	press, ok := EncodeMouse(MouseX10, MousePress, MouseLeft, 1, 1, Modifiers{})
	if !ok {
		t.Fatal("expected ok")
	}
	want := []byte{0x1B, '[', 'M', 32, 33, 33} // button 0 + 32, col 1+32, row 1+32
	if !bytes.Equal(press, want) {
		t.Fatalf("X10 press = %v, want %v", press, want)
	}
}

func TestBracketedPasteWrap(t *testing.T) {
	wrapped := WrapBracketedPaste([]byte("hello"), true)
	want := "\x1b[200~hello\x1b[201~"
	if string(wrapped) != want {
		t.Fatalf("wrapped = %q, want %q", wrapped, want)
	}
	unwrapped := WrapBracketedPaste([]byte("hello"), false)
	if string(unwrapped) != "hello" {
		t.Fatalf("unwrapped = %q", unwrapped)
	}
}
