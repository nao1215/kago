//go:build windows

package windows

import (
	"context"
	"os"
	"testing"
	"time"
	"unsafe"

	win "golang.org/x/sys/windows"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// TestHumanInputStopsTheSession runs the test client on the desktop, holds
// shift, and reports a human mouse event through the hook procedure: the
// hooks had seen kago's own input as injected, the held key is released,
// Changes wakes, every later operation fails with the human input error,
// and Stop still ends the application.
func TestHumanInputStopsTheSession(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Skip("needs KAGO_TESTAPP and the interactive desktop (make e2e-windows)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d, err := New(ctx, 320, 240, Options{})
	if err != nil {
		t.Fatal(err)
	}
	s, ok := d.(*session)
	if !ok {
		t.Fatalf("New returned %T", d)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := s.Launch(ctx, driver.App{Command: app}); err != nil {
		t.Fatal(err)
	}
	shift := namedKeys["shift"]
	if err := s.inject(t.Context(), []input{press(shift)}); err != nil {
		t.Fatal(err)
	}
	if err := poll(ctx, func() (bool, error) { return s.monitor.injected.Load() > 0 && keyDown(shift.code), nil }, nil); err != nil {
		t.Fatalf("the hooks never saw kago's shift press: %v", err)
	}
	for len(s.Changes()) > 0 {
		<-s.Changes()
	}
	human := mouseHookInfo{pt: point{1, 2}}
	// #nosec G103 -- The hook procedure reads the MSLLHOOKSTRUCT it is given.
	mouseHook(0, 0x200, uintptr(unsafe.Pointer(&human)))
	select {
	case <-s.Changes():
	case <-ctx.Done():
		t.Fatal("Changes did not wake after human input")
	}
	if err := poll(ctx, func() (bool, error) { return !keyDown(shift.code), nil }, nil); err != nil {
		t.Fatalf("shift is still held after human input: %v", err)
	}
	_, err = s.Capture(ctx)
	if code, ok := diag.Of(err); !ok || code != diag.HumanInput {
		t.Fatalf("Capture after human input: %v", err)
	}
	if err := s.Input(ctx, gui.Input{Kind: gui.Key, Text: "x"}); err == nil {
		t.Fatal("Input after human input succeeded")
	} else if code, ok := diag.Of(err); !ok || code != diag.HumanInput {
		t.Fatalf("Input after human input: %v", err)
	}
	exit, err := s.Stop(ctx, 0)
	if err != nil || exit.Request != closeRequest || exit.Signal != "" || exit.Code != 0 {
		t.Fatalf("Stop after human input: %+v, %v", exit, err)
	}
}

// keyDown reads the asynchronous state of a virtual key.
func keyDown(vk uint16) bool {
	r, _, _ := win.NewLazySystemDLL("user32.dll").NewProc("GetAsyncKeyState").Call(uintptr(vk))
	return r&0x8000 != 0
}
