package driver

import (
	"strings"
	"testing"
)

func TestCheckSize(t *testing.T) {
	for _, c := range []struct {
		width, height int
		ok            bool
	}{
		{1, 1, true}, {MaxSide, MaxPixels / MaxSide, true}, {0, 1, false}, {1, 0, false},
		{MaxSide + 1, 1, false}, {1, MaxSide + 1, false}, {MaxSide, MaxSide, false},
	} {
		if err := CheckSize(c.width, c.height); (err == nil) != c.ok {
			t.Errorf("CheckSize(%d, %d) = %v, want ok=%t", c.width, c.height, err, c.ok)
		}
	}
}

func TestInputKindPointer(t *testing.T) {
	for kind, pointer := range map[InputKind]bool{"": false, Key: false, Type: false, Click: true, Move: true, Drag: true, Wheel: true} {
		if kind.Pointer() != pointer {
			t.Errorf("%q.Pointer() = %t", kind, !pointer)
		}
	}
}

func TestParseChord(t *testing.T) {
	for text, want := range map[string]string{
		"ctrl-a": "ctrl a", "Ctrl-Shift-N": "ctrl shift N", "-": "minus", "ctrl-minus": "ctrl minus",
		"+": "+", "ctrl-+": "ctrl +", "A": "A", "F10": "f10", "esc": "esc", "backtab": "shift tab",
		"ctrl-@": "ctrl @", "ctrl-\\": "ctrl \\", "é": "é", "alt-enter": "alt enter",
	} {
		keys, err := ParseChord(text)
		if err != nil || strings.Join(keys, " ") != want {
			t.Errorf("ParseChord(%q) = %q, %v; want %q", text, keys, err, want)
		}
	}
	for text, want := range map[string]string{
		"ctrl+a": "join them with '-'", "ctrl-": "empty key", "": "empty key", "a--b": "empty key",
		"Escape": "unknown key", "return": "unknown key", "ctrl-foo": "unknown key",
	} {
		if _, err := ParseChord(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseChord(%q) = %v; want an error with %q", text, err, want)
		}
	}
}
