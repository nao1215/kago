package engine

import (
	"encoding/json"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/spec"
)

func TestReportEscapesContent(t *testing.T) {
	dir := t.TempDir()
	r := Result{Name: "<script>alert(1)</script>", Error: "<img src=x onerror=alert(1)>", Steps: []Trace{{AfterState: map[string]any{"window_title": "<script>dialog</script>", "window": 42}}}}
	if err := WriteReport(dir, []Result{r}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The caller supplies a local spec, baseline or artifact path to this file operation.
	data, err := os.ReadFile(filepath.Join(dir, "report.html"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), r.Name) || !strings.Contains(string(data), "&lt;script&gt;") {
		t.Fatal("report did not escape scenario text")
	}
	if !strings.Contains(string(data), "window_title") || !strings.Contains(string(data), "&lt;script&gt;dialog&lt;/script&gt;") {
		t.Fatal("driver target missing or unescaped")
	}
	if err := WriteReport(filepath.Join(dir, "report.html", "child"), nil); err == nil {
		t.Fatal("write failure hidden")
	}
}

// TestReportReplaceFailure proves a report that cannot replace its file fails
// and leaves neither a partial report nor its temporary file behind.
func TestReportReplaceFailure(t *testing.T) {
	dir := t.TempDir()
	// A non-empty directory where report.json goes cannot be renamed over.
	if err := os.MkdirAll(filepath.Join(dir, "report.json", "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteReport(dir, []Result{{Name: "case"}}); err == nil {
		t.Fatal("report replaced a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "report.json" {
			t.Fatalf("left %s behind", entry.Name())
		}
	}
}

func TestReportMeasurements(t *testing.T) {
	dir := t.TempDir()
	rss := uint64(8192)
	result := Result{Name: "case", RSSEnd: &rss, Steps: []Trace{{Measurement: &Measurement{Name: "case.op", Duration: 25 * time.Millisecond, RSS: 4096}}}}
	if err := WriteReport(dir, []Result{result}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The report is inside the test-owned directory.
	page, err := os.ReadFile(filepath.Join(dir, "report.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"case.op", "25ms", "4096 bytes", "8192 bytes"} {
		if !strings.Contains(string(page), want) {
			t.Fatal("measurement absent", want)
		}
	}
}

func TestReportPreservesIndividualSamples(t *testing.T) {
	dir := t.TempDir()
	result := Result{Name: "case", Error: "later failure"}
	for i, elapsed := range []time.Duration{26 * time.Millisecond, 520 * time.Millisecond, 27 * time.Millisecond} {
		result.Steps = append(result.Steps, Trace{Measurement: &Measurement{Name: "case.filter", Sample: i + 1, Duration: elapsed, RSS: 4096}})
	}
	if err := WriteReport(dir, []Result{result}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The report is inside the test-owned directory.
	data, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded []Result
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, []Result{result}) {
		t.Fatal("report aggregated or lost individual samples", string(data))
	}
	if metrics := measurements(decoded); metrics[0].Value != float64(27*time.Millisecond) {
		t.Fatal("metrics median changed", metrics)
	}
}

func TestReportDurationRoundTrip(t *testing.T) {
	dir := t.TempDir()
	step := spec.Step{Wait: &spec.Wait{StableFor: dur("1500ms"), Timeout: dur("2s")}}
	if err := WriteReport(dir, []Result{{Name: "case", Steps: []Trace{{Step: step}}}}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The report is inside the test-owned directory.
	data, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"stable_for": "1500ms"`) {
		t.Fatalf("duration spelling not kept:\n%s", data)
	}
	var results []Result
	if err := json.Unmarshal(data, &results); err != nil || !reflect.DeepEqual(results[0].Steps[0].Step, step) {
		t.Fatal("report did not decode back", err)
	}
	var d spec.Duration
	for _, bad := range []string{`"0s"`, `5`, `"x"`} {
		if json.Unmarshal([]byte(bad), &d) == nil {
			t.Fatal("accepted", bad)
		}
	}
}

// TestStepThumbnails checks the names and the scaling of the step
// thumbnails the HTML report shows: each spans the frame, so the contrasting
// corner pixel of the fake window lands in the thumbnail's corner.
func TestStepThumbnails(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	options.DebugSteps = true
	key := "red"
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key}, {Shot: &spec.Shot{AllowBlank: true, Name: "red"}}}
	r := runFake(t, suite, options, newFake())
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	step := r.Steps[0]
	for got, want := range map[string]string{step.Before: "001-before.jpg", step.After: "001-after.jpg", step.DebugBefore: "001-before.png", step.DebugAfter: "001-after.png"} {
		if filepath.Base(got) != want {
			t.Errorf("artifact %q, want %s", got, want)
		}
	}
	for _, phase := range []string{"before", "after"} {
		state := filepath.Join(options.Artifacts, filepath.Dir(step.Before), "001-"+phase+"-state.json")
		if _, err := os.Stat(state); err != nil {
			t.Errorf("driver state of the %s frame: %v", phase, err)
		}
	}
	for _, tc := range []struct {
		name   string
		inside color.RGBA
	}{{step.Before, color.RGBA{A: 255}}, {step.After, color.RGBA{R: 255, A: 255}}} {
		// #nosec G304 -- The path names an artifact of this test.
		file, err := os.Open(filepath.Join(options.Artifacts, tc.name))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(file)
		if cerr := file.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != 240 || b.Dy() != 240 {
			t.Fatalf("%s: thumbnail %v, want 240x240 for an 8x8 frame", tc.name, b)
		}
		corner := color.RGBA{R: ^tc.inside.R, G: ^tc.inside.G, B: ^tc.inside.B, A: 255}
		for _, p := range []struct {
			x, y int
			want color.RGBA
		}{{5, 5, tc.inside}, {120, 120, tc.inside}, {234, 5, tc.inside}, {5, 234, tc.inside}, {234, 234, corner}} {
			if !near(img.At(p.x, p.y), p.want) {
				t.Errorf("%s: pixel %d,%d is %v, want about %v", tc.name, p.x, p.y, img.At(p.x, p.y), p.want)
			}
		}
	}
}

// near reports whether c is within JPEG error of want on every channel.
func near(c color.Color, want color.RGBA) bool {
	r, g, b, _ := c.RGBA()
	for _, d := range []int{int(r>>8) - int(want.R), int(g>>8) - int(want.G), int(b>>8) - int(want.B)} {
		if d > 48 || d < -48 {
			return false
		}
	}
	return true
}
