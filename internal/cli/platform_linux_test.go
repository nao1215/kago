//go:build linux

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/driver"
)

// TestBlockInputIsWindowsOnly refuses --block-input on Linux, whose drivers
// run the application on a private display that no one else's input reaches.
func TestBlockInputIsWindowsOnly(t *testing.T) {
	var out bytes.Buffer
	code := Run(context.Background(), []string{"run", "--block-input", t.TempDir()}, &out, &out)
	if code != 3 || !strings.HasPrefix(out.String(), "KGO3001: --block-input applies to the Windows driver") {
		t.Fatalf("exit %d: %q", code, out.String())
	}
}

// TestDisplayVars maps each --display to the key of its values in a spec's
// vars, and refuses a spec whose var has no value for the selected display
// before any scenario starts.
func TestDisplayVars(t *testing.T) {
	for display, want := range map[string]driver.Display{displayX11: driver.DisplayX11, displayWayland: driver.DisplayWayland} {
		selected, err := platformDriver(platformOptions{display: display})
		if err != nil || selected.display != want {
			t.Fatalf("--display %s: %q %v", display, selected.display, err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "vars.kago.yaml")
	source := "version: '1'\nvars: {top: {x11: 36}}\napp: {command: kago-no-such-app, size: [320, 240]}\nscenarios: [{name: s, steps: [{click: [1, '${top}']}]}]\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code := Run(context.Background(), []string{"run", "--display", "wayland", "--artifacts-dir", filepath.Join(dir, "trace"), path}, &out, &out)
	if code != 2 || !strings.Contains(out.String(), `vars.kago.yaml:4: s: click: "${top}": var top has no value for display wayland (it has values for x11)`) {
		t.Fatalf("exit %d: %q", code, out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "trace")); !os.IsNotExist(err) {
		t.Fatal("the run started before the vars were evaluated:", err)
	}
}
