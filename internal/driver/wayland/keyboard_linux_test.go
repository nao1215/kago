//go:build linux

package wayland

import (
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/driver"
)

// Every key name a chord accepts has a key code.
func TestKeymap_NamedKeysAllMapped(t *testing.T) {
	var m keymap
	for _, name := range driver.NamedKeys {
		if _, grew, err := m.lookup(name); err != nil || grew {
			t.Errorf("%s: grew=%t err=%v", name, grew, err)
		}
	}
}

// Printable ASCII is on the US layout, uppercase and symbols on its
// shifted level, so typing it never grows the keymap.
func TestKeymap_ASCIIOnUSLayout(t *testing.T) {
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
	if k, _, _ := m.lookup("a"); k.code != 30 {
		t.Errorf("a is evdev %d, want 30", k.code)
	}
	if k, _, _ := m.lookup("A"); k.code != 30 || !k.shift {
		t.Errorf("A is %+v, want shifted 30", k)
	}
}

// A character outside the layout gets its own code once, and the keymap
// text declares it.
func TestKeymap_GrowsForOtherCharacters(t *testing.T) {
	var m keymap
	first, grew, err := m.lookup("日")
	if err != nil || !grew || first.code != extraBase {
		t.Fatalf("first: %+v grew=%t err=%v", first, grew, err)
	}
	again, grew, err := m.lookup("日")
	if err != nil || grew || again != first {
		t.Fatalf("again: %+v grew=%t err=%v", again, grew, err)
	}
	second, _, _ := m.lookup("é")
	if second.code != extraBase+1 {
		t.Fatalf("second code %d", second.code)
	}
	text := m.text()
	for _, want := range []string{"<KG000> = 776;", "<KG001> = 777;", "key <KG000> { [ U65E5 ] };", "key <KG001> { [ U00E9 ] };", "maximum = 777;", `include "pc+us+inet(evdev)"`} {
		if !strings.Contains(text, want) {
			t.Errorf("keymap lacks %q:\n%s", want, text)
		}
	}
}

func TestKeymap_RejectsUnknownAndOverflow(t *testing.T) {
	var m keymap
	if _, _, err := m.lookup("notakey"); err == nil {
		t.Fatal("accepted an unknown key name")
	}
	for i := range maxExtra {
		if _, _, err := m.lookup(string(rune(0x4e00 + i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := m.lookup(string(rune(0x4e00 + maxExtra))); err == nil {
		t.Fatal("grew past maxExtra")
	}
}

func TestKeymap_EmptyTextKeepsStandardRange(t *testing.T) {
	var m keymap
	if text := m.text(); !strings.Contains(text, "maximum = 255;") || strings.Contains(text, "<KG") {
		t.Fatalf("keymap without extras:\n%s", text)
	}
}
