//go:build e2e && linux

package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestHeadlessCarriageReturn checks that a carriage return in typed text
// reaches the application as the Return key, as a line feed does, and not
// as the U+000D character: the X11 test application records each keysym.
func TestHeadlessCarriageReturn(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "return.kago.yaml")
	typed := filepath.Join(dir, "typed")
	source := fmt.Sprintf("version: '1'\napp:\n  command: %s\n  size: [320, 240]\n  env: {KAGO_TYPED: %q}\nsettling: {stable_for: 500ms, timeout: 20s}\nscenarios:\n  - name: carriage-return\n    steps:\n      - type: \"x\\rz\"\n      - shot: delivered\n", app, typed)
	// #nosec G703 -- The YAML path is inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("carriage return exit %d", code)
	}
	// #nosec G304 -- The path is the test-owned application's receipt file.
	data, err := os.ReadFile(typed)
	if want := "x\uff0dz"; err != nil || string(data) != want {
		t.Fatalf("decoded input %q: %v, want %q", data, err, want)
	}
}
