//go:build e2e && linux

package integration

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func verifyMinimumSize(t *testing.T, app, mode string) {
	t.Helper()
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "minimum.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], timeout: 60s, env: {KAGO_MIN_SIZE: %q}}\nscenarios: [{name: minimum, steps: [{shot: refused}]}]\n", app, mode)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 4 {
		t.Fatalf("minimum size exit %d", code)
	}
	if time.Since(started) >= 30*time.Second {
		t.Fatal("known impossible size waited for a timeout")
	}
	// #nosec G304 -- This report was generated in the test-owned directory.
	report, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"KGO4005", "320x240", "400x300", "WM_NORMAL_HINTS", "app.size", "[400, 300]"} {
		if !bytes.Contains(report, []byte(want)) {
			t.Fatalf("missing %q: %s", want, report)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "__screens__")); !os.IsNotExist(err) {
		t.Fatal("refused size approved", err)
	}
}
