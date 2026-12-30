package gui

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

// TestParseChord resolves cmdorctrl as each system means it, whatever system
// the test runs on.
func TestParseChord(t *testing.T) {
	for _, goos := range []string{"linux", "windows", "darwin"} {
		shortcut, other := "ctrl", "super"
		if goos == "darwin" {
			shortcut, other = "super", "ctrl"
		}
		for text, want := range map[string]string{
			"cmdorctrl-3": shortcut + " 3", "cmdorctrl-shift-n": shortcut + " shift n",
			"cmdorctrl-" + other + "-a": shortcut + " " + other + " a",
			"ctrl-a":                    "ctrl a", "Ctrl-Shift-N": "ctrl shift N", "-": "minus", "ctrl-minus": "ctrl minus",
			"+": "+", "ctrl-+": "ctrl +", "A": "A", "F10": "f10", "esc": "esc", "backtab": "shift tab",
			"ctrl-@": "ctrl @", "ctrl-\\": "ctrl \\", "é": "é", "alt-enter": "alt enter",
		} {
			keys, err := ParseChord(text, goos)
			if err != nil || strings.Join(keys, " ") != want {
				t.Errorf("ParseChord(%q, %s) = %q, %v; want %q", text, goos, keys, err, want)
			}
		}
		for text, want := range map[string]string{
			"cmdorctrl-" + shortcut + "-a": "duplicate modifier", shortcut + "-cmdorctrl-a": "duplicate modifier",
			"cmdorctrl-cmdorctrl-a": "duplicate modifier", "ctrl-Ctrl-a": "duplicate modifier",
			"cmd-a": "unknown key", "commandorcontrol-a": "unknown key",
			"ctrl+a": "join them with '-'", "ctrl-": "empty key", "": "empty key", "a--b": "empty key",
			"Escape": "unknown key", "return": "unknown key", "ctrl-foo": "unknown key",
		} {
			if _, err := ParseChord(text, goos); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("ParseChord(%q, %s) = %v; want an error with %q", text, goos, err, want)
			}
		}
	}
}

// TestPointerPoints accepts the values each pointer action needs and names
// what is missing otherwise; a kind it does not know is left to the driver.
func TestPointerPoints(t *testing.T) {
	for _, tc := range []struct {
		in   Input
		want string
	}{
		{Input{Kind: Click}, "pointer action needs coordinates"},
		{Input{Kind: Move, Points: []int{1}}, "pointer action needs coordinates"},
		{Input{Kind: Drag, Points: []int{1, 2}}, "drag needs four coordinates"},
		{Input{Kind: Wheel, Points: []int{1, 2}}, "wheel needs three values"},
		{Input{Kind: Wheel, Points: []int{1, 2, 3, 4}}, "wheel needs three values"},
		{Input{Kind: Click, Points: []int{1, 2}}, ""},
		{Input{Kind: Drag, Points: []int{1, 2, 3, 4}}, ""},
		{Input{Kind: Wheel, Points: []int{1, 2, -3}}, ""},
		{Input{Kind: "hover", Points: []int{1, 2}}, ""},
	} {
		p, err := tc.in.PointerPoints()
		if tc.want == "" && (err != nil || len(p) != len(tc.in.Points)) || tc.want != "" && (err == nil || err.Error() != tc.want) {
			t.Errorf("%+v: %v %v, want %q", tc.in, p, err, tc.want)
		}
	}
}

// TestSelectsActive selects the subject for "" and subject, the active
// window for active, and rejects any other selection.
func TestSelectsActive(t *testing.T) {
	for w, want := range map[Window]bool{"": false, Subject: false, Active: true} {
		if got, err := w.SelectsActive(); err != nil || got != want {
			t.Errorf("%q: %t %v", w, got, err)
		}
	}
	if _, err := Window("popup").SelectsActive(); err == nil || err.Error() != `unknown window selection "popup"` {
		t.Fatal(err)
	}
}
