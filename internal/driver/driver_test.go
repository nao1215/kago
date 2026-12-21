package driver

import (
	"runtime"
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

func TestModifierResolve(t *testing.T) {
	for goos, want := range map[string]Modifier{"darwin": Super, "windows": Ctrl, "linux": Ctrl} {
		if got := Modifier("cmdorctrl").Resolve(goos); got != want {
			t.Errorf("cmdorctrl on %s = %q, want %q", goos, got, want)
		}
		for _, mod := range []Modifier{Ctrl, Alt, Shift, Super} {
			if got := mod.Resolve(goos); got != mod {
				t.Errorf("%s on %s = %q", mod, goos, got)
			}
		}
	}
}

func TestParseChord(t *testing.T) {
	shortcut, other := "ctrl", "super"
	if runtime.GOOS == "darwin" {
		shortcut, other = "super", "ctrl"
	}
	for text, want := range map[string]string{
		"cmdorctrl-3": shortcut + " 3", "cmdorctrl-shift-n": shortcut + " shift n",
		"cmdorctrl-" + other + "-a": shortcut + " " + other + " a",
		"ctrl-a":                    "ctrl a", "Ctrl-Shift-N": "ctrl shift N", "-": "minus", "ctrl-minus": "ctrl minus",
		"+": "+", "ctrl-+": "ctrl +", "A": "A", "F10": "f10", "esc": "esc", "backtab": "shift tab",
		"ctrl-@": "ctrl @", "ctrl-\\": "ctrl \\", "é": "é", "alt-enter": "alt enter",
	} {
		keys, err := ParseChord(text)
		if err != nil || strings.Join(keys, " ") != want {
			t.Errorf("ParseChord(%q) = %q, %v; want %q", text, keys, err, want)
		}
	}
	for text, want := range map[string]string{
		"cmdorctrl-" + shortcut + "-a": "duplicate modifier", shortcut + "-cmdorctrl-a": "duplicate modifier",
		"cmdorctrl-cmdorctrl-a": "duplicate modifier", "ctrl-Ctrl-a": "duplicate modifier",
		"cmd-a": "unknown key", "commandorcontrol-a": "unknown key",
		"ctrl+a": "join them with '-'", "ctrl-": "empty key", "": "empty key", "a--b": "empty key",
		"Escape": "unknown key", "return": "unknown key", "ctrl-foo": "unknown key",
	} {
		if _, err := ParseChord(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseChord(%q) = %v; want an error with %q", text, err, want)
		}
	}
}
