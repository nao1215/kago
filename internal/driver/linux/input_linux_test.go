//go:build linux

package linux

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/driver"
)

func TestKeySymbols(t *testing.T) {
	for name, want := range map[string]uint32{"ctrl": 0xffe3, "enter": 0xff0d, "backspace": 0xff08, "esc": 0xff1b, "pagedown": 0xff56, "pageup": 0xff55, "period": 46, "comma": 44, "greater": 62, "less": 60, "bracketright": 93, "bracketleft": 91, "question": 63, "f1": 0xffbe, "F11": 0xffc8, "minus": 45, "A": 65, "日": 0x010065e5} {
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
	if len(keySymbols) != len(driver.NamedKeys) {
		t.Fatalf("%d keysyms for %d named keys", len(keySymbols), len(driver.NamedKeys))
	}
	for _, name := range driver.NamedKeys {
		if _, ok := keySymbols[name]; !ok {
			t.Fatalf("named key %s has no keysym", name)
		}
	}
}

func TestPointerAcknowledgement(t *testing.T) {
	calls := 0
	err := awaitPointer(context.Background(), 900, 12, func() (*xproto.QueryPointerReply, error) {
		calls++
		if calls < 3 {
			return &xproto.QueryPointerReply{SameScreen: true, RootX: 640, RootY: 400}, nil
		}
		return &xproto.QueryPointerReply{SameScreen: true, RootX: 900, RootY: 12}, nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("accepted stale position: calls=%d err=%v", calls, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	err = awaitPointer(ctx, 900, 12, func() (*xproto.QueryPointerReply, error) {
		return &xproto.QueryPointerReply{SameScreen: true, RootX: 640, RootY: 400}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "remained at (640,400)") {
		t.Fatalf("stuck pointer accepted: %v", err)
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
	if _, err := unusedKey(mapping, 8); err == nil {
		t.Fatal("live keycode reused")
	}
	if _, err := unusedKey(&xproto.GetKeyboardMappingReply{}, 8); err == nil {
		t.Fatal("empty map accepted")
	}
}

func TestButtonAcknowledgement(t *testing.T) {
	for _, down := range []bool{true, false} {
		calls := 0
		err := awaitButton(context.Background(), 1, down, func() (*xproto.QueryPointerReply, error) {
			calls++
			pressed := down
			if calls < 3 {
				pressed = !down
			}
			mask := uint16(0)
			if pressed {
				mask = xproto.ButtonMask1
			}
			return &xproto.QueryPointerReply{Mask: mask}, nil
		})
		if err != nil || calls != 3 {
			t.Fatal("unacknowledged button", calls, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := awaitButton(ctx, 1, true, func() (*xproto.QueryPointerReply, error) { return &xproto.QueryPointerReply{}, nil }); err == nil {
		t.Fatal("missing button accepted")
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
