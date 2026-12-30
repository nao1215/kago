//go:build linux

package wayland

import (
	"errors"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/gui"
)

// Every key name a chord accepts has a key code.
func TestKeymapNamedKeysAllMapped(t *testing.T) {
	var m keymap
	for _, name := range gui.NamedKeys {
		if _, grew, err := m.lookup(name); err != nil || grew {
			t.Errorf("%s: grew=%t err=%v", name, grew, err)
		}
	}
}

// A line break, \n or \r, is the enter key and a tab the tab key, as on
// Windows and macOS, without lending a spare key.
func TestKeymapLineBreaksAndTabs(t *testing.T) {
	var m keymap
	for text, name := range map[string]string{"\n": "enter", "\r": "enter", "\t": "tab"} {
		k, changed, err := m.lookup(text)
		if err != nil || changed || k != namedCodes[name] {
			t.Errorf("%q: %+v changed=%t err=%v, want the %s key %+v", text, k, changed, err, name, namedCodes[name])
		}
	}
}

// Printable ASCII is on the US layout, uppercase and symbols on its
// shifted level, so typing it never grows the keymap.
func TestKeymapASCIIOnUSLayout(t *testing.T) {
	var m keymap
	for r := rune(' '); r <= '~'; r++ {
		k, grew, err := m.lookup(string(r))
		if err != nil || grew {
			t.Fatalf("%q: grew=%t err=%v", r, grew, err)
		}
		wantShift := strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZ!@#$%^&*()_+{}:\"~|<>?", r)
		if k.shift != wantShift {
			t.Errorf("%q: shift=%t, want %t", r, k.shift, wantShift)
		}
	}
	if k, _, err := m.lookup("a"); err != nil || k.code != 30 {
		t.Errorf("a is evdev %d (%v), want 30", k.code, err)
	}
	if k, _, err := m.lookup("A"); err != nil || k.code != 30 || !k.shift {
		t.Errorf("A is %+v (%v), want shifted 30", k, err)
	}
}

// A character outside the layout borrows a spare key once, and the keymap
// text rebinds that key.
func TestKeymapLendsSpareKeys(t *testing.T) {
	var m keymap
	first, changed, err := m.lookup("日")
	if err != nil || !changed || first.code != spareFirst {
		t.Fatalf("first: %+v changed=%t err=%v", first, changed, err)
	}
	again, changed, err := m.lookup("日")
	if err != nil || changed || again != first {
		t.Fatalf("again: %+v changed=%t err=%v", again, changed, err)
	}
	second, _, err := m.lookup("é")
	if err != nil || second.code != spareFirst+1 {
		t.Fatalf("second code %d", second.code)
	}
	text := m.text()
	for _, want := range []string{"override key <FK13> { [ U65E5 ] };", "override key <FK14> { [ U00E9 ] };", `include "pc+us+inet(evdev)"`, `include "evdev"`} {
		if !strings.Contains(text, want) {
			t.Errorf("keymap lacks %q:\n%s", want, text)
		}
	}
}

// With every spare key bound, lookup asks for a fence; after release the
// first spare key is lent again.
func TestKeymapSparesTakenThenReleased(t *testing.T) {
	var m keymap
	for i := range spareKeys {
		if _, _, err := m.lookup(string(rune(0x4e00 + i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := m.lookup(string(rune(0x4e00 + spareKeys))); !errors.Is(err, errSparesTaken) {
		t.Fatalf("got %v, want errSparesTaken", err)
	}
	m.release()
	k, changed, err := m.lookup(string(rune(0x4e00 + spareKeys)))
	if err != nil || !changed || k.code != spareFirst {
		t.Fatalf("after release: %+v changed=%t err=%v", k, changed, err)
	}
	if _, _, err := m.lookup("notakey"); err == nil {
		t.Fatal("accepted an unknown key name")
	}
}

// A key name for a character on the shifted level presses shift as the
// character itself does: question reaches the client as ?, not /.
func TestShiftedNamedKeys(t *testing.T) {
	for name, want := range map[string]bool{
		"question": true, "plus": true, "less": true, "greater": true, "Question": true,
		"?": true, "+": true, "A": true,
		"minus": false, "hyphen": false, "comma": false, "period": false, "bracketleft": false, "ctrl": false, "shift": false,
		"/": false, "a": false, "日": false, "notakey": false,
	} {
		if got := shifted(name); got != want {
			t.Errorf("shifted(%q) = %t, want %t", name, got, want)
		}
	}
	for _, name := range gui.NamedKeys {
		k, _, err := (&keymap{}).lookup(name)
		if err != nil {
			t.Fatal(err)
		}
		if shifted(name) != k.shift {
			t.Errorf("%s: shifted %t, but its key is %+v", name, shifted(name), k)
		}
	}
}

func TestKeymapTextWithoutSpares(t *testing.T) {
	var m keymap
	if text := m.text(); strings.Contains(text, "override") {
		t.Fatalf("keymap without spares rebinds a key:\n%s", text)
	}
}

// The modifier masks are those of the US keymap's real modifiers.
func TestModifierMasks(t *testing.T) {
	for name, want := range map[string]uint32{"shift": 1, "ctrl": 4, "alt": 8, "super": 64} {
		if got := modifierMasks[namedCodes[name].code]; got != want {
			t.Errorf("%s mask %d, want %d", name, got, want)
		}
	}
}
