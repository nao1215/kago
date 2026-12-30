//go:build windows

package windows

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// TestChordEvents checks that a chord presses its keys in order and
// releases them in reverse, that a shifted character brings shift, and that
// a character without a key travels as Unicode packets.
func TestChordEvents(t *testing.T) {
	events, err := chordEvents("ctrl-shift-n")
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, e := range events {
		k := e.keyboard()
		verb := "down"
		if k.flags&keyUp != 0 {
			verb = "up"
		}
		order = append(order, verb+":"+string(rune(k.vk)))
	}
	if want := []string{"down:\x11", "down:\x10", "down:N", "up:N", "up:\x10", "up:\x11"}; !slices.Equal(order, want) {
		t.Fatalf("ctrl-shift-n events %q, want %q", order, want)
	}
	if _, err := chordEvents("ctrl+a"); err == nil {
		t.Fatal("a chord joined with + accepted")
	}
	events = typeEvents("😀\n")
	if len(events) != 6 || events[0].keyboard().flags != keyUnicode || events[4].keyboard().vk != 0x0D {
		t.Fatalf("type events %d", len(events))
	}
}

// TestPointerEvents checks the times of a double-click's presses and the
// wheel's direction.
func TestPointerEvents(t *testing.T) {
	events := clickEvents(gui.Left, 2, 1000)
	if len(events) != 4 || events[0].mouse.time != 1000-clickGap || events[2].mouse.time != 1000 || events[1].mouse.flags != mouseLeftUp {
		t.Fatalf("double-click events %+v", events)
	}
	// #nosec G115 -- The wheel delta travels as a two's complement DWORD.
	if up := wheelEvents(-2); len(up) != 2 || int32(up[0].mouse.data) != wheelDelta {
		t.Fatalf("wheel up %+v", up)
	}
	// #nosec G115 -- The wheel delta travels as a two's complement DWORD.
	if down := wheelEvents(1); len(down) != 1 || int32(down[0].mouse.data) != -wheelDelta {
		t.Fatalf("wheel down %+v", down)
	}
}

// TestAwaitInputReadFencesABusyApplication keeps the test client busy for
// 1.2 s with b, sends x and checks that AwaitInputRead returns only after
// the client handled x: its character is in the client's log.
func TestAwaitInputReadFencesABusyApplication(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Skip("needs KAGO_TESTAPP and the interactive desktop (make e2e-windows)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	log := filepath.Join(t.TempDir(), "input")
	d, err := New(ctx, 320, 240, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := d.Launch(ctx, driver.App{Command: app, Env: map[string]string{"KAGO_INPUT_LOG": log}}); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	for _, key := range []string{"b", "x"} {
		if err := d.Input(ctx, gui.Input{Kind: gui.Key, Text: key}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.AwaitInputRead(ctx); err != nil {
		t.Fatal(err)
	}
	waited := time.Since(began)
	// #nosec G304 -- The log is inside the test-owned directory.
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "char U+0078") {
		t.Fatalf("AwaitInputRead returned after %s, before the client handled x:\n%s", waited, data)
	}
	if waited < time.Second {
		t.Fatalf("AwaitInputRead returned after %s, sooner than the client's busy 1.2 s", waited)
	}
}
