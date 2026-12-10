//go:build windows

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/spec"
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

// TestWindowsShellCommand runs a shell: true command line on Windows, where
// /bin/sh does not exist: the sh on the PATH runs it, as Git for Windows'
// does on the runners.
func TestWindowsShellCommand(t *testing.T) {
	name, args, err := spec.CommandLine("echo kago | tr a-z A-Z", true)
	if err != nil {
		t.Fatal(err)
	}
	output, err := process.Run(context.Background(), t.TempDir(), os.Environ(), name, args...)
	if err != nil || strings.TrimSpace(string(output)) != "KAGO" {
		t.Fatalf("%s %q: %q %v", name, args, output, err)
	}
}

// TestWindowsShellKeepsBackslashes passes a shell: true command with a
// wildcard character and backslashes to the shell unchanged. Git for
// Windows' sh globs an argument holding ? or * and takes a backslash pair
// for one while it does, so rosier's printf '\\\\?\\%s' wrote \?\ instead
// of \\?\.
func TestWindowsShellKeepsBackslashes(t *testing.T) {
	const want = `\\?\C:\a b\*.txt`
	name, args, err := spec.CommandLine(`printf '%s' '`+want+`'`, true)
	if err != nil {
		t.Fatal(err)
	}
	output, err := process.Run(context.Background(), t.TempDir(), os.Environ(), name, args...)
	if err != nil || string(output) != want {
		t.Fatalf("%s %q: %q %v, want %q", name, args, output, err, want)
	}
}
