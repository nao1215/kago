package engine

import (
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

// TestEvidenceSaveLinksRelativeToTheRun writes an artifact into the
// scenario's directory and links it as the report does, under the scenario's
// name, so the report reads it from the run's artifacts directory.
func TestEvidenceSaveLinksRelativeToTheRun(t *testing.T) {
	run := t.TempDir()
	v := evidence{dir: filepath.Join(run, "opens"), scenario: "opens"}
	var target string
	if err := v.save("initial-actual.png", painted(color.RGBA{B: 255, A: 255}), &target); err != nil {
		t.Fatal(err)
	}
	if target != filepath.Join("opens", "initial-actual.png") {
		t.Fatalf("link %q", target)
	}
	if _, err := os.Stat(filepath.Join(run, target)); err != nil {
		t.Fatalf("the link does not name the written file: %v", err)
	}
	if got := v.link("003-flight", "index.html"); got != filepath.Join("opens", "003-flight", "index.html") {
		t.Fatalf("nested link %q", got)
	}
}
