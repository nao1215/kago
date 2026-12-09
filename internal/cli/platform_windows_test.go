//go:build windows

package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/driver"
)

// TestWindowsRunsOneScenarioAtATime refuses --parallel above 1 instead of
// running scenarios one at a time unasked, accepts it when --metrics-out
// makes the run serial anyway, and refuses --display, a Linux option. The
// accepted invocations stop at the empty spec directory.
func TestWindowsRunsOneScenarioAtATime(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "--parallel", "2", dir}, "KGO3001: --parallel 2: this driver sends real input to the one interactive desktop"},
		{[]string{"run", "--display", "x11", dir}, "KGO3001: --display selects a Linux display server"},
		{[]string{"run", "--parallel", "1", dir}, "KGO3002: no *.kago.yaml"},
		{[]string{"run", dir}, "KGO3002: no *.kago.yaml"},
		{[]string{"run", "--parallel", "8", "--metrics-out", filepath.Join(dir, "m.json"), dir}, "KGO3002: no *.kago.yaml"},
	} {
		var out bytes.Buffer
		if code := Run(context.Background(), tc.args, &out, &out); code != 3 || !strings.HasPrefix(out.String(), tc.want) {
			t.Fatalf("%v: exit %d: %q, want %q", tc.args, code, out.String(), tc.want)
		}
	}
}

// TestWindowsDisplayVars selects the windows values of a spec's vars.
func TestWindowsDisplayVars(t *testing.T) {
	selected, err := platformDriver(platformOptions{})
	if err != nil || selected.display != driver.DisplayWindows {
		t.Fatalf("%q %v", selected.display, err)
	}
}
