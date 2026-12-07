//go:build e2e && linux

package integration

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linux"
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

// presentedFrame launches app with a border and Present and returns the frame
// shown once the window has been quiet for half a second. The frame goes wrong
// only after the window manager removed the border, so an early frame proves
// nothing.
func presentedFrame(t *testing.T, app string) *image.RGBA {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session, err := linux.New(ctx, 320, 240)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := session.Launch(ctx, driver.App{Command: app, Env: map[string]string{"KAGO_BORDER": "1"}}); err != nil {
		t.Fatal(err)
	}
	quiet := time.NewTimer(500 * time.Millisecond)
	defer quiet.Stop()
	for waiting := true; waiting; {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-session.Changes():
			quiet.Reset(500 * time.Millisecond)
		case <-quiet.C:
			waiting = false
		}
	}
	frame, err := session.Capture(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}
