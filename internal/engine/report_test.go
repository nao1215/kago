package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/frame"
	"github.com/nao1215/kago/internal/frame/frametest"
	"github.com/nao1215/kago/internal/fsutil"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"

	"github.com/nao1215/kago/internal/driver"
)

func TestReportEscapesContent(t *testing.T) {
	dir := t.TempDir()
	r := result.Result{Name: "<script>alert(1)</script>", Error: "<img src=x onerror=alert(1)>", Steps: []result.Trace{{AfterState: map[string]any{"window_title": "<script>dialog</script>", "window": 42}}}}
	if err := WriteReport(dir, []result.Result{r}); err != nil {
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
	if err := WriteReport(dir, []result.Result{{Name: "case"}}); err == nil {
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
	res := result.Result{Name: "case", RSSEnd: &rss, Steps: []result.Trace{{Measurement: &result.Measurement{Name: "case.op", Duration: 25 * time.Millisecond, RSS: 4096}}}}
	if err := WriteReport(dir, []result.Result{res}); err != nil {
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
	res := result.Result{Name: "case", Error: "later failure"}
	for i, elapsed := range []time.Duration{26 * time.Millisecond, 520 * time.Millisecond, 27 * time.Millisecond} {
		res.Steps = append(res.Steps, result.Trace{Measurement: &result.Measurement{Name: "case.filter", Sample: i + 1, Duration: elapsed, RSS: 4096}})
	}
	if err := WriteReport(dir, []result.Result{res}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The report is inside the test-owned directory.
	data, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded []result.Result
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, []result.Result{res}) {
		t.Fatal("report aggregated or lost individual samples", string(data))
	}
	if metrics := measurements(decoded); metrics[0].Value != float64(27*time.Millisecond) {
		t.Fatal("metrics median changed", metrics)
	}
}

func TestReportDurationRoundTrip(t *testing.T) {
	dir := t.TempDir()
	step := spec.Step{Wait: &spec.Wait{StableFor: dur("1500ms"), Timeout: dur("2s")}}
	if err := WriteReport(dir, []result.Result{{Name: "case", Steps: []result.Trace{{Step: step}}}}); err != nil {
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
	var results []result.Result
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

type debugDriver struct {
	*fakeDriver
	inspections int
}

func (d *debugDriver) Inspect(context.Context) (map[string]any, error) {
	d.inspections++
	return map[string]any{"inspection": d.inspections}, nil
}

func checkFramePNG(t *testing.T, path string, want *image.RGBA, level png.CompressionLevel) {
	t.Helper()
	data, err := fsutil.ReadRegular(path, fsutil.Unbounded)
	if err != nil {
		t.Fatal(err)
	}
	var expected bytes.Buffer
	enc := png.Encoder{CompressionLevel: level}
	if err := enc.Encode(&expected, want); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, expected.Bytes()) {
		t.Errorf("%s: bytes differ from compression level %d", filepath.Base(path), level)
	}
	decoded, err := frame.DecodePNG(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Rect != want.Rect || !bytes.Equal(decoded.Pix, want.Pix) {
		t.Errorf("%s: decoded pixels changed", path)
	}
}

func TestDebugStepFrames(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	options.DebugSteps = true
	key := "red"
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key}, {Shot: &spec.Shot{AllowBlank: true, Name: "red"}}}
	device := &debugDriver{fakeDriver: newFake()}
	before := device.frame
	r := Run(t.Context(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	trace := r.Steps[0]
	checkFramePNG(t, filepath.Join(options.Artifacts, trace.DebugBefore), before, png.BestSpeed)
	checkFramePNG(t, filepath.Join(options.Artifacts, trace.DebugAfter), device.frame, png.BestSpeed)
	checkFramePNG(t, filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "red.png"), device.frame, png.DefaultCompression)
	if trace.BeforeState["inspection"] != 1 || trace.AfterState["inspection"] != 2 {
		t.Fatalf("phase inspections: before %v, after %v", trace.BeforeState, trace.AfterState)
	}
	if bytes.Equal(before.Pix, device.frame.Pix) {
		t.Fatal("input did not change the frame")
	}
	if trace.InputDuration <= 0 || trace.WaitDuration <= 0 || trace.CaptureDuration <= 0 {
		t.Fatalf("missing phase timings: %+v", trace)
	}
	options.DebugSteps = false
	r = runFake(t, suite, options, newFake())
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	if r.Steps[0].DebugBefore != "" || r.Steps[0].DebugAfter != "" {
		t.Fatal("debug images enabled without request")
	}
}

func TestDebugStepFrameWriteFailure(t *testing.T) {
	for _, phase := range []string{"before", "after"} {
		t.Run(phase, func(t *testing.T) {
			suite, options := makeSpec(t)
			options.DebugSteps = true
			key := "red"
			suite.Scenarios[0].Steps = []spec.Step{{Key: &key}}
			device := newFake()
			before := device.frame
			name := "001-" + phase + ".png"
			if err := os.MkdirAll(filepath.Join(options.Artifacts, "test", name), 0o700); err != nil {
				t.Fatal(err)
			}
			r := runFake(t, suite, options, device)
			if len(r.Steps) != 1 || !strings.Contains(r.Steps[0].Error, "KGO5001") || !strings.Contains(r.Error, name) {
				t.Fatalf("failed %s write: %+v", phase, r)
			}
			if got := device.frame != before; got != (phase == "after") {
				t.Fatalf("input delivered = %t at failed %s write", got, phase)
			}
		})
	}
}

type failedFlightDriver struct {
	*fakeDriver
	artifacts string
}

func (d *failedFlightDriver) SelectWindow(ctx context.Context, window gui.Window) error {
	if window != gui.Active {
		return d.fakeDriver.SelectWindow(ctx, window)
	}
	dir := filepath.Join(d.artifacts, "test")
	frames, err := filepath.Glob(filepath.Join(dir, "001-flight", "frame-001-*.png"))
	if err != nil {
		return err
	}
	if len(frames) != 1 {
		return fmt.Errorf("missing first recording frame: %v", frames)
	}
	// The next window includes the same first frame with the same timestamp.
	if err := os.MkdirAll(filepath.Join(dir, "002-flight", filepath.Base(frames[0])), 0o700); err != nil {
		return err
	}
	return errors.New("window selection failed")
}

func TestCachedFlightWriteFailure(t *testing.T) {
	suite, options := makeSpec(t)
	options.DebugSteps = true
	key := "red"
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key}, {Window: gui.Active, Key: &key}}
	device := &failedFlightDriver{fakeDriver: newFake(), artifacts: options.Artifacts}
	r := Run(t.Context(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
	if len(r.Steps) != 2 || r.Steps[0].Flight == "" {
		t.Fatalf("missing first recording: %+v", r)
	}
	failed := r.Steps[1]
	if failed.Flight != "" || !strings.Contains(failed.Error, "window selection failed") {
		t.Fatalf("failed step: %+v", failed)
	}
	for _, want := range []string{failed.Error, "KGO5001", filepath.Join("002-flight", "frame-001-")} {
		if !strings.Contains(r.Error, want) {
			t.Errorf("scenario error %q lacks %q", r.Error, want)
		}
	}
}

func TestThumbnailMatchesReferenceWithoutPerPixelAllocations(t *testing.T) {
	img := frametest.Padded(321, 199, 3)
	for y := range img.Rect.Dy() {
		for x := range img.Rect.Dx() {
			c := color.RGBA{R: byte(x & 127), G: byte(y & 127), B: byte((x ^ y) & 127), A: 128}
			img.SetRGBA(img.Rect.Min.X+x, img.Rect.Min.Y+y, c)
		}
	}
	const width = 240
	height := img.Rect.Dy() * width / img.Rect.Dx()
	ref := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			ref.Set(x, y, img.At(img.Rect.Min.X+x*img.Rect.Dx()/width, img.Rect.Min.Y+y*img.Rect.Dy()/height))
		}
	}
	var want bytes.Buffer
	if err := jpeg.Encode(&want, ref, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatal(err)
	}
	e := execution{evidence: evidence{dir: t.TempDir()}}
	var path string
	allocs := testing.AllocsPerRun(3, func() {
		var err error
		path, err = e.thumbnail(0, "before", img)
		if err != nil {
			t.Fatal(err)
		}
	})
	// #nosec G304 -- The thumbnail is inside the test directory.
	got, err := os.ReadFile(e.evidence.path(path))
	if err != nil || !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("thumbnail differs from reference JPEG, read error %v", err)
	}
	// Allow the JPEG encoder and file writer their fixed overhead.
	if allocs >= 1000 {
		t.Fatalf("writing a %dx%d thumbnail took %g allocations", width, height, allocs)
	}
}

func BenchmarkTraceThumbnail(b *testing.B) {
	e := execution{evidence: evidence{dir: b.TempDir()}}
	img := frametest.Solid(1280, 800, color.RGBA{B: 7, A: 255})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := e.thumbnail(0, "before", img); err != nil {
			b.Fatal(err)
		}
	}
}
