//go:build e2e && linux

package integration

import (
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

// approvePixels approves the spec source as name.kago.yaml in a new test
// directory and checks the pixel at (100, 100) of each approved image of
// scenario name.
func approvePixels(t *testing.T, name, source string, want map[string]color.RGBA) {
	t.Helper()
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, name+".kago.yaml")
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("%s exit %d", name, code)
	}
	for image, pixel := range want {
		verifyPixel(t, filepath.Join(dir, "__screens__", "linux-x11-320x240", name, image+".png"), pixel)
	}
}
