//go:build windows

package platform

import (
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/gui"
)

// TestWindowsRunsOneScenarioAtATime selects the Windows driver, which runs
// one scenario at a time, with the windows values of a spec's vars, and
// refuses --display, a Linux option.
func TestWindowsRunsOneScenarioAtATime(t *testing.T) {
	selected, err := Select(Options{})
	if err != nil || selected.Display != gui.DisplayWindows || !selected.Serial || selected.Factory == nil {
		t.Fatalf("%+v %v", selected, err)
	}
	_, err = Select(Options{Display: DisplayX11, DisplaySet: true})
	if code, ok := diag.Of(err); !ok || code.ExitCode() != 3 || !strings.HasPrefix(err.Error(), "KGO3001: --display selects a Linux display server") {
		t.Fatalf("%v", err)
	}
}
