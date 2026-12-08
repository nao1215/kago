//go:build windows

package process

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestLookPathOnWindows proves a bare command name is found on the child's
// Path whatever the variable's case, with an extension from PATHEXT, and
// that a name with a directory is used as written.
func TestLookPathOnWindows(t *testing.T) {
	bin := t.TempDir()
	exe := filepath.Join(bin, "kago-probe.EXE")
	if err := os.WriteFile(exe, []byte("MZ"), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{"Path=" + bin, "PATHEXT=.COM;.EXE"}
	got, err := lookPath("kago-probe", env, "")
	if err != nil || got != exe {
		t.Fatalf("lookPath = %q, %v; want %q", got, err, exe)
	}
	if got, err := lookPath("kago-probe.exe", env, ""); err != nil || !filepath.IsAbs(got) {
		t.Fatalf("a name with its extension: %q, %v", got, err)
	}
	if _, err := lookPath("kago-absent", env, ""); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("a missing command: %v", err)
	}
	for _, name := range []string{`C:\tools\app.exe`, "C:/tools/app.exe", `.\app`} {
		if got, err := lookPath(name, env, ""); err != nil || got != name {
			t.Fatalf("%s resolved to %q, %v", name, got, err)
		}
	}
	if got, err := lookPath("kago-probe", []string{"PATHEXT=.EXE"}, ""); err != nil || got != "kago-probe" {
		t.Fatalf("without Path: %q, %v", got, err)
	}
}
