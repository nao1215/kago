//go:build windows

package windows

import (
	"strings"
	"testing"
	"unsafe"

	"github.com/nao1215/kago/internal/diag"
	win "golang.org/x/sys/windows"
)

// TestHookTellsHumanFromInjectedInput feeds the hook procedures the
// structures Windows passes them: an injected event only counts, the first
// event without the injected flag stops the session once and names the
// device, and later events change nothing.
func TestHookTellsHumanFromInjectedInput(t *testing.T) {
	aborted := 0
	m := &monitor{changed: func() {}, aborted: func() { aborted++ }, destroyed: map[win.HWND]uint64{}, hidden: map[win.HWND]uint64{}}
	if !current.CompareAndSwap(nil, m) {
		t.Fatal("another monitor is current")
	}
	t.Cleanup(func() { current.CompareAndSwap(m, nil) })
	key := keyboardHookInfo{vk: 0x41, flags: keyInjected}
	// #nosec G103 -- The hook procedure reads the structure it is given.
	keyboardHook(0, 0x100, uintptr(unsafe.Pointer(&key)))
	mouse := mouseHookInfo{pt: point{5, 6}, flags: mouseInjected}
	// #nosec G103 -- The hook procedure reads the structure it is given.
	mouseHook(0, 0x200, uintptr(unsafe.Pointer(&mouse)))
	if m.injected.Load() != 2 || m.interrupted() != nil || aborted != 0 {
		t.Fatalf("injected input: count %d, interrupted %v, aborted %d", m.injected.Load(), m.interrupted(), aborted)
	}
	mouse.flags = 0
	// #nosec G103 -- The hook procedure reads the structure it is given.
	mouseHook(0, 0x201, uintptr(unsafe.Pointer(&mouse)))
	key.flags = 0
	// #nosec G103 -- The hook procedure reads the structure it is given.
	keyboardHook(0, 0x100, uintptr(unsafe.Pointer(&key)))
	err := m.interrupted()
	if code, ok := diag.Of(err); !ok || code != diag.HumanInput || aborted != 1 {
		t.Fatalf("human input: %v (aborted %d times)", err, aborted)
	}
	if !strings.Contains(err.Error(), "mouse input that kago did not send") || !strings.Contains(err.Error(), "(5, 6)") {
		t.Fatalf("the error does not name the first human event: %v", err)
	}
	// A negative code carries no event.
	key.flags = 0
	before := m.injected.Load()
	// #nosec G103 -- The hook procedure reads the structure it is given.
	keyboardHook(^uintptr(0), 0x100, uintptr(unsafe.Pointer(&key)))
	if m.injected.Load() != before || aborted != 1 {
		t.Fatal("a hook call without an event was counted")
	}
}
