//go:build linux

package x11

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"

	"github.com/nao1215/kago/internal/gui"
)

func TestKeySymbols(t *testing.T) {
	for name, want := range map[string]uint32{"ctrl": 0xffe3, "enter": 0xff0d, "backspace": 0xff08, "esc": 0xff1b, "pagedown": 0xff56, "pageup": 0xff55, "period": 46, "comma": 44, "greater": 62, "less": 60, "bracketright": 93, "bracketleft": 91, "question": 63, "f1": 0xffbe, "F11": 0xffc8, "minus": 45, "A": 65, "日": 0x010065e5, "\n": 0xff0d, "\r": 0xff0d, "\t": 0xff09, "é": 0xe9} {
		got, err := symbol(name)
		if err != nil || got != want {
			t.Fatalf("%s: %#x %v want %#x", name, got, err, want)
		}
	}
	for _, name := range []string{"missing-key", "Escape", "Return", "Next", "Prior"} {
		if _, err := symbol(name); err == nil {
			t.Fatalf("unknown key %s accepted", name)
		}
	}
	if len(keySymbols) != len(gui.NamedKeys) {
		t.Fatalf("%d keysyms for %d named keys", len(keySymbols), len(gui.NamedKeys))
	}
	for _, name := range gui.NamedKeys {
		if _, ok := keySymbols[name]; !ok {
			t.Fatalf("named key %s has no keysym", name)
		}
	}
}

func TestUnicodeKeyAllocation(t *testing.T) {
	mapping := &xproto.GetKeyboardMappingReply{KeysymsPerKeycode: 2, Keysyms: []xproto.Keysym{97, 65, 0, 0, 0, 0}}
	for _, want := range []xproto.Keycode{10, 9} {
		code, err := unusedKey(mapping, 8)
		if err != nil || code != want {
			t.Fatal(code, err, want)
		}
		mapping.Keysyms[int(code-8)*2] = 0x010065e5
	}
	if _, err := unusedKey(mapping, 8); !errors.Is(err, errNoUnusedKey) {
		t.Fatal("live keycode reused:", err)
	}
	if _, err := unusedKey(&xproto.GetKeyboardMappingReply{}, 8); err == nil || errors.Is(err, errNoUnusedKey) {
		t.Fatal("empty map accepted as a full one:", err)
	}
}

// A long string of distinct characters must reuse a small set of spare keycodes,
// and never reuse one the client may still be decoding.
func TestKeyPoolReusesOnlyFencedKeycodes(t *testing.T) {
	var pool keyPool
	spare := []xproto.Keycode{200, 201, 202}
	fences := 0
	for i := range 1000 {
		sym := uint32(0x01004e00 + i)
		if _, ok := pool.lookup(sym); ok {
			t.Fatalf("U+%04X assigned before use", sym)
		}
		code, ok := xproto.Keycode(0), false
		if len(spare) > 0 {
			code, spare, ok = spare[0], spare[1:], true
		}
		if !ok {
			code, ok = pool.evict()
		}
		if !ok {
			pool.fence()
			fences++
			code, ok = pool.evict()
		}
		if !ok {
			t.Fatalf("no keycode for character %d", i)
		}
		if old, held := pool.syms[code]; held {
			t.Fatalf("keycode %d still holds U+%04X", code, old)
		}
		pool.assign(sym, code)
		if again, ok := pool.lookup(sym); !ok || again != code {
			t.Fatalf("U+%04X lost its keycode", sym)
		}
	}
	if len(pool.syms) != 3 || fences < 300 {
		t.Fatalf("held %d keycodes after %d fences", len(pool.syms), fences)
	}
	pool.retain(func(code xproto.Keycode, _ uint32) bool { return code != 200 })
	if _, held := pool.syms[200]; held {
		t.Fatal("remapped keycode kept")
	}
}

// TestMigratedKeySpellings proves that every key value the specs used before
// the atago chord syntax resolves, in its new spelling, to the same keysyms in
// the same order, so the same keys and the same shift handling reach the client.
func TestMigratedKeySpellings(t *testing.T) {
	// The resolver before the change: '+'-joined parts, this name table, F1..F12, or one character.
	oldNames := map[string]uint32{"ctrl": 0xffe3, "control": 0xffe3, "shift": 0xffe1, "alt": 0xffe9, "super": 0xffeb, "escape": 0xff1b, "return": 0xff0d, "enter": 0xff0d, "tab": 0xff09, "backspace": 0xff08, "delete": 0xffff, "home": 0xff50, "end": 0xff57, "left": 0xff51, "up": 0xff52, "right": 0xff53, "down": 0xff54, "pageup": 0xff55, "pagedown": 0xff56, "space": 32, "question": 63, "period": 46, "comma": 44, "greater": 62, "less": 60, "bracketright": 93, "bracketleft": 91, "next": 0xff56, "prior": 0xff55, "plus": 43, "minus": 45}
	old := func(text string) []uint32 {
		parts := strings.Split(text, "+")
		if text == "+" {
			parts = []string{"plus"}
		}
		var syms []uint32
		for _, part := range parts {
			if sym, ok := oldNames[strings.ToLower(part)]; ok {
				syms = append(syms, sym)
				continue
			}
			if r := []rune(part); len(r) == 1 {
				syms = append(syms, uint32(r[0]))
				continue
			}
			var n int
			if _, err := fmt.Sscanf(strings.ToUpper(part), "F%d", &n); err != nil || n < 1 || n > 12 {
				t.Fatalf("old resolver rejects %q", text)
			}
			// #nosec G115 -- n is checked to be in 1..12.
			syms = append(syms, uint32(0xffbd+n))
		}
		return syms
	}
	for before, after := range map[string]string{
		"Right": "right", "Left": "left", "Up": "up", "Down": "down", "End": "end", "Escape": "esc", "Return": "enter",
		"BackSpace": "backspace", "Prior": "pageup", "Next": "pagedown", "space": "space", "question": "question",
		"period": "period", "comma": "comma", "less": "less", "greater": "greater", "bracketleft": "bracketleft",
		"bracketright": "bracketright", "F6": "f6", "F7": "f7", "F8": "f8", "F9": "f9", "F10": "f10", "F11": "f11",
		"ctrl+a": "ctrl-a", "ctrl+b": "ctrl-b", "ctrl+s": "ctrl-s", "ctrl+o": "ctrl-o", "ctrl+n": "ctrl-n",
		"ctrl+4": "ctrl-4", "ctrl+5": "ctrl-5", "ctrl+home": "ctrl-home", "alt+f": "alt-f", "alt+m": "alt-m",
		"alt+t": "alt-t", "alt+n": "alt-n", "alt+i": "alt-i", "ctrl+shift+n": "ctrl-shift-n", "ctrl+shift+p": "ctrl-shift-p",
		"ctrl+shift+e": "ctrl-shift-e", "x": "x", "A": "A", "2": "2", "+": "+", "minus": "-", "control+a": "ctrl-a",
	} {
		keys, err := gui.ParseChord(after, runtime.GOOS)
		if err != nil {
			t.Fatalf("%s: %v", after, err)
		}
		var syms []uint32
		for _, key := range keys {
			sym, err := symbol(key)
			if err != nil {
				t.Fatalf("%s: %v", after, err)
			}
			syms = append(syms, sym)
		}
		if want := old(before); fmt.Sprint(syms) != fmt.Sprint(want) {
			t.Errorf("%q resolved to %#x, %q to %#x", before, want, after, syms)
		}
	}
}

// pingingDisplay is a fakeDisplay whose clients all support _NET_WM_PING
// and stay mapped; it answers every ping as soon as it reads the ping, after
// delay(window) for the pinged window.
func pingingDisplay(t *testing.T, s *session, delay func(xproto.Window) time.Duration) *fakeDisplay {
	t.Helper()
	d := newFakeDisplay(t, func(r fakeRequest) []byte {
		switch r.major {
		case 20: // GetProperty: WM_PROTOCOLS lists _NET_WM_PING.
			data := make([]byte, 28)
			xgb.Put32(data, uint32(xproto.AtomAtom))
			xgb.Put32(data[8:], 1)
			xgb.Put32(data[24:], uint32(s.atoms.netWmPing))
			reply := fakeReply(data)
			reply[1] = 32
			return reply
		case 3: // GetWindowAttributes: mapped.
			data := make([]byte, 36)
			data[18] = xproto.MapStateViewable
			return fakeReply(data)
		case 25: // SendEvent: the pinged client reads the ping after its delay.
			<-time.After(delay(xproto.Window(xgb.Get32(r.body))))
		}
		return nil
	})
	s.conn, s.root, s.atoms.wmProtocols, s.atoms.netWmPing = d.conn, 1, 2, 3
	s.atoms.names = map[string]xproto.Atom{"WM_PROTOCOLS": 2}
	s.loop.changes, s.loop.done = make(chan struct{}, 1), make(chan struct{})
	go s.events()
	return d
}

// TestUnicodeReuseFencesTheRecipient proves a spare keycode is remapped for
// another character only after the client that received the typed keys, a
// helper's dialog that is slow to read them, answered its pings, not only
// after the responsive selected client did.
func TestUnicodeReuseFencesTheRecipient(t *testing.T) {
	const subject, helper = xproto.Window(10), xproto.Window(30)
	s := &session{sel: selection{window: subject, subject: subject}, lastInput: lastInput{recipient: helper}}
	d := pingingDisplay(t, s, func(window xproto.Window) time.Duration {
		if window == helper {
			return 50 * time.Millisecond
		}
		return 0
	})
	s.keyboard.unicode.assign(0x01004e00, 200)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	code, err := s.reuseKey(ctx, 0x01004e01)
	if err != nil || code != 200 {
		t.Fatalf("reuse: %d %v", code, err)
	}
	var pinged []xproto.Window
	for _, r := range d.matching(func(r fakeRequest) bool { return r.major == 25 }) {
		pinged = append(pinged, xproto.Window(xgb.Get32(r.body)))
	}
	if !slices.Equal(pinged, []xproto.Window{helper, helper}) {
		t.Fatalf("pinged %v before reusing a keycode, want the receiving helper twice", pinged)
	}
}
