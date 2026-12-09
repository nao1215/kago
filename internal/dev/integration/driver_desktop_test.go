//go:build e2e && (windows || darwin)

package integration

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/driver"
)

// keepFrame captures the session and writes the frame under
// KAGO_E2E_ARTIFACTS, so the CI evidence shows what the driver captured
// after real input.
func keepFrame(t *testing.T, name string, ctx context.Context, session driver.Driver) *image.RGBA {
	t.Helper()
	frame, err := session.Capture(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv("KAGO_E2E_ARTIFACTS")
	if dir == "" {
		return frame
	}
	dir = filepath.Join(dir, "captures")
	// #nosec G703 -- The maintainer selects the directory for E2E evidence.
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 G703 -- The evidence file is named after the test inside that directory.
	f, err := os.Create(filepath.Join(dir, strings.ReplaceAll(t.Name(), "/", "_")+"-"+name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, frame); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return frame
}
