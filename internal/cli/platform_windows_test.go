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

// TestWindowsShellCommand runs a shell: true command through cmd.exe, as
// atago does, with an embedded double quote that reaches cmd.exe as written:
// Go's escaping would have turned it into \".
func TestWindowsShellCommand(t *testing.T) {
	t.Setenv(spec.ShellVariable, "")
	command, err := spec.CommandLine(`echo kago& echo "a b"`, true)
	if err != nil {
		t.Fatal(err)
	}
	if !command.Verbatim || !strings.EqualFold(filepath.Base(command.Name), "cmd.exe") {
		t.Fatalf("shell %+v, want cmd.exe started verbatim", command)
	}
	output, err := process.RunWith(context.Background(), t.TempDir(), process.Environment(os.Environ(), command.Env), process.Options{Verbatim: true}, command.Name, command.Args...)
	if got := strings.ReplaceAll(string(output), "\r\n", "\n"); err != nil || got != "kago\n\"a b\"\n" {
		t.Fatalf("%+v: %q %v", command, output, err)
	}
}

// TestWindowsShellKeepsBackslashes passes a command with a wildcard
// character and backslashes unchanged to the POSIX shell KAGO_SHELL names.
// Git for Windows' bash globs an argument holding ? or * and takes a
// backslash pair in it for one, so rosier's printf '\\\\?\\%s' wrote \?\
// instead of \\?\.
func TestWindowsShellKeepsBackslashes(t *testing.T) {
	const bash = `C:\Program Files\Git\bin\bash.exe`
	if _, err := os.Stat(bash); err != nil {
		// The GitHub runners have it, so the check runs there for sure.
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatalf("no Git for Windows bash on the runner: %v", err)
		}
		t.Skipf("no Git for Windows bash: %v", err)
	}
	t.Setenv(spec.ShellVariable, bash)
	const want = `\\?\C:\a b\*.txt`
	command, err := spec.CommandLine(`printf '%s' '`+want+`'`, true)
	if err != nil {
		t.Fatal(err)
	}
	output, err := process.Run(context.Background(), t.TempDir(), process.Environment(os.Environ(), command.Env), command.Name, command.Args...)
	if err != nil || string(output) != want {
		t.Fatalf("%+v: %q %v, want %q", command, output, err, want)
	}
}
