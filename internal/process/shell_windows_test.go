//go:build windows

package process

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/spec"
)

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
	output, err := RunWith(context.Background(), t.TempDir(), Environment(os.Environ(), command.Env), Options{Verbatim: true}, command.Name, command.Args...)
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
	output, err := Run(context.Background(), t.TempDir(), Environment(os.Environ(), command.Env), command.Name, command.Args...)
	if err != nil || string(output) != want {
		t.Fatalf("%+v: %q %v, want %q", command, output, err, want)
	}
}
