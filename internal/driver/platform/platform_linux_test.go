//go:build linux

package platform

import (
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/gui"
)

// TestBlockInputIsWindowsOnly refuses --block-input on Linux, whose drivers
// run the application on a private display that no one else's input reaches.
func TestBlockInputIsWindowsOnly(t *testing.T) {
	_, err := Select(Options{Display: DisplayX11, BlockInput: true})
	if code, ok := diag.Of(err); !ok || code.ExitCode() != 3 || !strings.HasPrefix(err.Error(), "KGO3001: --block-input applies to the Windows driver") {
		t.Fatalf("%v", err)
	}
}

// TestDisplayVars maps each --display to the key of its values in a spec's
// vars, and refuses a display kago has no driver for.
func TestDisplayVars(t *testing.T) {
	for display, want := range map[string]gui.Display{DisplayX11: gui.DisplayX11, displayWayland: gui.DisplayWayland} {
		selected, err := Select(Options{Display: display})
		if err != nil || selected.Display != want || selected.Serial || selected.Factory == nil {
			t.Fatalf("--display %s: %+v %v", display, selected, err)
		}
	}
	if _, err := Select(Options{Display: "mir"}); err == nil || err.Error() != `KGO3001: unknown --display "mir" (want x11 or wayland)` {
		t.Fatalf("%v", err)
	}
}
