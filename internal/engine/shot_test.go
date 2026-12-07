package engine

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBaselineLifecycle(t *testing.T) {
	suite, options := makeSpec(t)
	missing := runFake(t, suite, options, newFake())
	if missing.Error == "" || missing.Execution {
		t.Fatal("missing baseline classification", missing)
	}
	options.Update = true
	if r := runFake(t, suite, options, newFake()); r.Error != "" {
		t.Fatal(r.Error)
	}
	options.Update = false
	if r := runFake(t, suite, options, newFake()); r.Error != "" {
		t.Fatal(r.Error)
	}
	base := filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test")
	extra := filepath.Join(base, "obsolete.png")
	// A second stale baseline checks that pruning does not stop after the first.
	second := filepath.Join(base, "older.png")
	for _, path := range []string{extra, second} {
		if err := savePNG(path, solid(8, 8, color.RGBA{A: 255})); err != nil {
			t.Fatal(err)
		}
	}
	if r := runFake(t, suite, options, newFake()); !strings.Contains(r.Error, "extra baseline") || r.Execution {
		t.Fatal(r)
	}
	options.Update = true
	if r := runFake(t, suite, options, newFake()); r.Error != "" {
		t.Fatal(r)
	}
	for _, path := range []string{extra, second} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("stale baseline not pruned", path)
		}
	}
	options.Update = false
	if err := savePNG(filepath.Join(base, "initial.png"), solid(4, 4, color.RGBA{A: 255})); err != nil {
		t.Fatal(err)
	}
	if r := runFake(t, suite, options, newFake()); !strings.Contains(r.Error, "size") || r.Execution {
		t.Fatal(r)
	}
}

func TestFailureArtifactsAndMask(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	if r := runFake(t, suite, options, newFake()); r.Error != "" {
		t.Fatal(r)
	}
	options.Update = false
	f := newFake()
	f.frame.SetRGBA(2, 2, color.RGBA{R: 255, A: 255})
	r := runFake(t, suite, options, f)
	if r.Error == "" || r.Execution {
		t.Fatal(r)
	}
	trace := r.Steps[0]
	// One of 64 pixels changed; the frame is 8x8.
	if trace.ChangedPercent == nil || *trace.ChangedPercent != 1.5625 || trace.ThresholdPercent == nil {
		t.Fatalf("changed %v", *trace.ChangedPercent)
	}
	for _, path := range []string{trace.Actual, trace.Approved, trace.Diff} {
		if path == "" {
			t.Fatal("missing artifact")
		}
		if _, err := loadPNG(filepath.Join(options.Artifacts, path)); err != nil {
			t.Fatal(err)
		}
	}
	diff, err := loadPNG(filepath.Join(options.Artifacts, trace.Diff))
	if err != nil {
		t.Fatal(err)
	}
	if diff.RGBAAt(2, 2) != (color.RGBA{R: 255, B: 255, A: 255}) {
		t.Fatal("diff did not mark changed pixel")
	}
	suite.Scenarios[0].Steps[0].Shot.Masks = [][]int{{2, 2, 1, 1}}
	f = newFake()
	f.frame.SetRGBA(2, 2, color.RGBA{R: 255, A: 255})
	if r := runFake(t, suite, options, f); r.Error != "" {
		t.Fatal("masked pixel failed", r)
	}
}

func TestKeepShotsOnApprovalAndComparison(t *testing.T) {
	suite, options := makeSpec(t)
	options.KeepShots = true
	for _, update := range []bool{true, false} {
		options.Update = update
		r := runFake(t, suite, options, newFake())
		if r.Error != "" {
			t.Fatal(r)
		}
		if r.Steps[0].Actual == "" {
			t.Fatal("keep-shots did not retain capture")
		}
		if _, err := loadPNG(filepath.Join(options.Artifacts, r.Steps[0].Actual)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBlankApprovalRejected(t *testing.T) {
	for _, pixel := range []color.RGBA{{}, {R: 12, G: 24, B: 36, A: 255}} {
		suite, options := makeSpec(t)
		options.Update = true
		f := blankFake(suite, pixel)
		suite.Scenarios[0].Steps[0].Shot.AllowBlank = false
		r := runFake(t, suite, options, f)
		if !r.Execution || !strings.Contains(r.Error, "KGO4003") {
			t.Fatalf("blank approval was not rejected: %+v", r)
		}
		path := filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "initial.png")
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("blank baseline persisted: %v", err)
		}
	}
}

func TestBlankBaselineAndExplicitExpectation(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	if r := runFake(t, suite, options, blankFake(suite, color.RGBA{A: 255})); r.Error != "" {
		t.Fatal(r.Error)
	}
	path := filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "initial.png")
	// #nosec G304 -- The baseline path is owned by this test.
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	suite.Scenarios[0].Steps[0].Shot.AllowBlank = false
	for _, update := range []bool{false, true} {
		options.Update = update
		if r := runFake(t, suite, options, blankFake(suite, color.RGBA{A: 255})); !strings.Contains(r.Error, "KGO4003") {
			t.Fatal(r)
		}
		// #nosec G304 -- The baseline path is owned by this test.
		data, err := os.ReadFile(path)
		if err != nil || string(data) != string(original) {
			t.Fatal("baseline changed after rejection", err)
		}
	}
	options.Update = false
	if r := runFake(t, suite, options, newFake()); !strings.Contains(r.Error, "approved shot initial") {
		t.Fatal(r)
	}
}

func TestShotRejectsResizedSubject(t *testing.T) {
	// One changed side is enough: the baseline directory is named after both.
	for _, size := range []image.Point{{6, 6}, {6, 8}, {8, 6}} {
		suite, options := makeSpec(t)
		options.Update = true
		f := newFake()
		f.frame = image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
		f.frame.SetRGBA(1, 1, color.RGBA{R: 255, A: 255})
		r := runFake(t, suite, options, f)
		got := fmt.Sprintf("%dx%d", size.X, size.Y)
		if !strings.Contains(r.Error, "KGO4005") || !strings.Contains(r.Error, got) || !strings.Contains(r.Error, "8x8") {
			t.Fatal(r.Error)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "initial.png")); !os.IsNotExist(err) {
			t.Fatal("resized subject approved", got, err)
		}
	}
}

// TestScreensLayout writes every admissible capture, passing or failing, to
// the artifacts directory in the layout of approved images.
func TestScreensLayout(t *testing.T) {
	suite, options := makeSpec(t)
	shot := filepath.Join(options.Artifacts, "__screens__", "test-8x8", "test", "initial.png")
	approved := filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "initial.png")
	if r := runFake(t, suite, options, newFake()); r.Error == "" {
		t.Fatal("missing baseline passed")
	}
	if _, err := loadPNG(shot); err != nil {
		t.Fatal("failing capture not written:", err)
	}
	options.Update = true
	if r := runFake(t, suite, options, newFake()); r.Error != "" {
		t.Fatal(r)
	}
	options.Update = false
	if err := os.Remove(shot); err != nil {
		t.Fatal(err)
	}
	if r := runFake(t, suite, options, newFake()); r.Error != "" {
		t.Fatal(r)
	}
	// #nosec G304 -- Both images lie in the test-owned temporary directory.
	written, err := os.ReadFile(shot)
	if err != nil {
		t.Fatal("passing capture not written:", err)
	}
	// #nosec G304 -- Both images lie in the test-owned temporary directory.
	want, err := os.ReadFile(approved)
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != string(want) {
		t.Fatal("written capture differs from the approved image of the same frame")
	}
}
