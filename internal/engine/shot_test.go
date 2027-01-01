package engine

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nao1215/kago/internal/artifact"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/frame"
	"github.com/nao1215/kago/internal/frame/frametest"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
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
		if err := savePNG(path, frametest.Solid(8, 8, color.RGBA{A: 255})); err != nil {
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
	if err := savePNG(filepath.Join(base, "initial.png"), frametest.Solid(4, 4, color.RGBA{A: 255})); err != nil {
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
	suite.Scenarios[0].Steps[0].Shot.Masks = rects([]int{2, 2, 1, 1})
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

// TestShotAtDisplayScale keeps a scaled display's images apart, expects the
// subject in device pixels and masks the device pixels a logical mask covers.
func TestShotAtDisplayScale(t *testing.T) {
	suite, options := makeSpec(t)
	scaled := func() *fakeDriver {
		f := newFake()
		f.scale = 200
		f.frame = image.NewRGBA(image.Rect(0, 0, 16, 16))
		f.frame.SetRGBA(1, 1, color.RGBA{R: 255, A: 255})
		return f
	}
	options.Update = true
	if r := runFake(t, suite, options, scaled()); r.Error != "" {
		t.Fatal(r)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8@200", "test", "initial.png")); err != nil {
		t.Fatal("scaled approval:", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8")); !os.IsNotExist(err) {
		t.Fatal("scaled approval wrote the unscaled directory", err)
	}
	logical := newFake()
	logical.scale = 200
	if r := runFake(t, suite, options, logical); !strings.Contains(r.Error, "KGO4005") || !strings.Contains(r.Error, "16x16") {
		t.Fatal("logical-size capture at 200%:", r.Error)
	}
	options.Update = false
	suite.Scenarios[0].Steps[0].Shot.Masks = rects([]int{2, 2, 1, 1})
	for _, c := range []struct {
		at   image.Point
		pass bool
	}{{image.Pt(4, 4), true}, {image.Pt(5, 5), true}, {image.Pt(6, 6), false}, {image.Pt(3, 4), false}} {
		f := scaled()
		f.frame.SetRGBA(c.at.X, c.at.Y, color.RGBA{G: 255, A: 255})
		if r := runFake(t, suite, options, f); (r.Error == "") != c.pass {
			t.Fatalf("change at %v: pass %t, error %q", c.at, c.pass, r.Error)
		}
	}
}

// unscaledDriver hides the fake's Scale, as a driver that is not
// driver.Scaled, such as the Linux ones.
type unscaledDriver struct{ driver.Driver }

// TestShotWithoutScaledDriver keeps a driver without a scale in the
// directory without a suffix.
func TestShotWithoutScaledDriver(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	f := newFake()
	res := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return unscaledDriver{f}, nil }, options)
	if res.Error != "" {
		t.Fatal(res.Error)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "initial.png")); err != nil {
		t.Fatal("approval without a scale:", err)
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

// resizingDriver shows a small window that grows to its full size a moment
// after launch, or after an input when grow is set, as a dialog that expands.
type resizingDriver struct {
	*fakeDriver
	mu    sync.Mutex
	grown bool
	after time.Duration
	input bool
}

func (d *resizingDriver) grow() {
	time.AfterFunc(d.after, func() {
		d.mu.Lock()
		d.grown = true
		d.mu.Unlock()
		select {
		case d.changes <- struct{}{}:
		default:
		}
	})
}

func (d *resizingDriver) Launch(ctx context.Context, a driver.App) error {
	if !d.input {
		d.grow()
	}
	return d.fakeDriver.Launch(ctx, a)
}

// TestScreenWaitTreatsAnotherSizeAsNotMatchedYet proves a frame of another
// size than the approved image is a screen that has not matched yet, both in
// a plain wait.screen and as the until of a record, while an invalid
// comparison under the shot's masks stays fatal.
func TestScreenWaitTreatsAnotherSizeAsNotMatchedYet(t *testing.T) {
	key := "open"
	for _, test := range []struct {
		name  string
		steps []spec.Step
		input bool
		error string
	}{
		{"wait.screen", []spec.Step{{Wait: &spec.Wait{Screen: "expanded", Timeout: dur("2s")}}}, false, ""},
		{"recorded", []spec.Step{{Key: &key, Record: &spec.Record{Name: "open", Until: &spec.Until{Screen: "expanded", Timeout: dur("2s")}}}}, true, ""},
		{"never grows", []spec.Step{{Wait: &spec.Wait{Screen: "expanded", Timeout: dur("100ms")}}}, true, "wait.screen expanded: the capture is 4x4, the approved image 8x8"},
		{"invalid mask of the shot", []spec.Step{{Wait: &spec.Wait{Screen: "expanded", Timeout: dur("2s")}}, {Shot: &spec.Shot{Name: "expanded", Masks: rects([]int{0, 0, 0, 1})}}}, true, "mask requires"},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := makeSpec(t)
			suite.Settling = spec.Settling{StableFor: dur("1ms"), Timeout: dur("2s")}
			suite.Scenarios[0].Steps = test.steps
			if err := savePNG(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "expanded.png"), painted(color.RGBA{G: 255, A: 255})); err != nil {
				t.Fatal(err)
			}
			d := &resizingDriver{fakeDriver: newFake(), after: 200 * time.Millisecond, input: test.input}
			res := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
			if test.error == "" {
				if res.Error != "" {
					t.Fatal(res.Error)
				}
				return
			}
			if !strings.Contains(res.Error, test.error) {
				t.Fatalf("error %q, want %q", res.Error, test.error)
			}
		})
	}
}

// TestShotReportsUnsavableEvidence proves a checkpoint whose capture or
// approved image cannot be saved fails as an output error, KGO5001, so a
// broken output directory is never read as a visual mismatch, a passed
// approval or an application failure.
func TestShotReportsUnsavableEvidence(t *testing.T) {
	blocked := func(t *testing.T, path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("artifacts", func(t *testing.T) {
		suite, options := makeSpec(t)
		blocked(t, options.Artifacts)
		r := runFake(t, suite, options, newFake())
		if !r.Execution || !r.Output || !strings.HasPrefix(r.Error, "KGO5001: ") || !strings.Contains(r.Error, "not a directory") {
			t.Fatalf("unsavable capture: %+v", r)
		}
	})
	t.Run("approval", func(t *testing.T) {
		suite, options := makeSpec(t)
		options.Update = true
		blocked(t, filepath.Join(filepath.Dir(suite.Path), "__screens__"))
		r := runFake(t, suite, options, newFake())
		if !r.Execution || !r.Output || !strings.HasPrefix(r.Error, "KGO5001: ") || !strings.Contains(r.Error, "__screens__") || r.SnapshotsUpdated != 0 {
			t.Fatalf("unsavable approval: %+v", r)
		}
	})
}

// TestSnapshotUpdateApprovesScreenWaitTarget proves kago snapshot update
// approves an image that a wait.screen waits for before the shot of the same
// name approves it: the wait settles instead of matching a missing or stale
// approved image. An image this run already approved is still matched.
func TestSnapshotUpdateApprovesScreenWaitTarget(t *testing.T) {
	red := painted(color.RGBA{R: 255, A: 255})
	key := "red"
	screen := func(timeout string) spec.Step {
		return spec.Step{Wait: &spec.Wait{Screen: "opened", Timeout: dur(timeout)}}
	}
	shot := func(name string) spec.Step { return spec.Step{Shot: &spec.Shot{Name: name}} }
	for _, test := range []struct {
		name     string
		baseline *image.RGBA
		steps    []spec.Step
		updated  int
	}{
		{name: "no approved image", steps: []spec.Step{{Key: &key}, screen("2s"), shot("opened")}, updated: 1},
		{name: "stale approved image", baseline: painted(color.RGBA{G: 255, A: 255}), steps: []spec.Step{{Key: &key}, screen("2s"), shot("opened")}, updated: 1},
		{name: "recorded input", steps: []spec.Step{{Key: &key, Record: &spec.Record{Name: "open", Until: (*spec.Until)(screen("2s").Wait)}}, shot("opened")}, updated: 1},
		{name: "inside a repeat", steps: []spec.Step{{Key: &key}, {Repeat: &spec.Repeat{Count: 1, Steps: []spec.Step{screen("2s"), shot("opened")}}}}, updated: 1},
		{name: "approved earlier in the run", steps: []spec.Step{{Key: &key}, shot("opened"), screen("2s")}, updated: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := makeSpec(t)
			options.Update = true
			suite.Settling = spec.Settling{StableFor: dur("20ms"), Timeout: dur("2s")}
			suite.Scenarios[0].Steps = test.steps
			approved := filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "opened.png")
			if test.baseline != nil {
				if err := savePNG(approved, test.baseline); err != nil {
					t.Fatal(err)
				}
			}
			r := runFake(t, suite, options, newFake())
			if r.Error != "" || r.SnapshotsUpdated != test.updated {
				t.Fatalf("update: %+v", r)
			}
			got, err := loadPNG(approved)
			if err != nil {
				t.Fatal(err)
			}
			if comparison, err := frame.Compare(red, got, nil, 0, 0); err != nil || !comparison.Match {
				t.Fatal("the approved image is not the screen after the input", err)
			}
		})
	}
}

// stuckReader never proves that the application read its input.
type stuckReader struct{ *fakeDriver }

func (s *stuckReader) AwaitInputRead(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

// TestSnapshotUpdateScreenWaitFencesUnsettledInput proves the settling that
// replaces wait.screen in snapshot update first waits until the application
// read input sent with after_input: false, so the approved image shows the
// reaction to it, and that the fence and the settling share the wait's timeout.
func TestSnapshotUpdateScreenWaitFencesUnsettledInput(t *testing.T) {
	key, off := "x", false
	steps := []spec.Step{{Key: &key, AfterInput: &off}, {Wait: &spec.Wait{Screen: "opened", Timeout: dur("300ms")}}, {Shot: &spec.Shot{Name: "opened"}}}
	suite, options := makeSpec(t)
	options.Update = true
	suite.Settling = spec.Settling{StableFor: dur("20ms"), Timeout: dur("5s")}
	suite.Scenarios[0].Steps = steps
	device := &lateReader{fakeDriver: newFake(), active: 1}
	if r := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options); r.Error != "" {
		t.Fatal(r.Error)
	}
	got, err := loadPNG(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "opened.png"))
	if err != nil {
		t.Fatal(err)
	}
	if device.fences != 1 || got.RGBAAt(1, 1) != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("fenced %d times, approved %v: the image from before the input was approved", device.fences, got.RGBAAt(1, 1))
	}
	stuck := &stuckReader{fakeDriver: newFake()}
	r := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return stuck, nil }, options)
	if !strings.Contains(r.Error, "deadline exceeded") || r.Steps[1].Duration > 2*time.Second {
		t.Fatalf("a fence that never ends was not bounded by the wait's timeout: %+v", r)
	}
}

// TestScreenWaitUsesTheShotsComparison proves wait.screen compares with the
// masks and threshold of the shot of the same name, not the suite's.
func TestScreenWaitUsesTheShotsComparison(t *testing.T) {
	for name, shot := range map[string]spec.Shot{
		"suite threshold": {Name: "target"},
		"shot masks":      {Name: "target", Masks: rects([]int{0, 0, 8, 8})},
		"shot threshold":  {Name: "target", Threshold: spec.Threshold{Channel: new(255)}},
	} {
		t.Run(name, func(t *testing.T) {
			suite, options := makeSpec(t)
			suite.Threshold = spec.Threshold{Channel: new(0), Percent: new(float64(0))}
			suite.Scenarios[0].Steps = []spec.Step{{Wait: &spec.Wait{Screen: "target", Timeout: dur("100ms")}}, {Shot: &shot}}
			if err := savePNG(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "target.png"), painted(color.RGBA{G: 255, A: 255})); err != nil {
				t.Fatal(err)
			}
			r := runFake(t, suite, options, newFake())
			if matched := r.Error == ""; matched != (name != "suite threshold") {
				t.Fatalf("matched %v: %s", matched, r.Error)
			}
			if name == "suite threshold" && !strings.Contains(r.Error, "wait.screen target") {
				t.Fatal(r.Error)
			}
		})
	}
}

// TestHoldScreen ends a screen wait once the match has held for stable_for:
// a frame that stops matching restarts the hold, the result is when the last
// run of matches began, and a match that never holds long enough times out.
func TestHoldScreen(t *testing.T) {
	run := func(hold, timeout time.Duration, frames []bool, gap time.Duration) (time.Time, time.Time, error) {
		changes := make(chan struct{})
		var mu sync.Mutex
		index := 0
		capture := func(context.Context) (*image.RGBA, error) {
			mu.Lock()
			defer mu.Unlock()
			frame := image.NewRGBA(image.Rect(0, 0, 1, 1))
			if frames[min(index, len(frames)-1)] {
				frame.Pix[0] = 1
			}
			return frame, nil
		}
		var last time.Time
		go func() {
			for range len(frames) - 1 {
				<-time.After(gap)
				mu.Lock()
				index++
				last = time.Now()
				mu.Unlock()
				changes <- struct{}{}
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		since, err := holdScreen(ctx, frameWatch{changes: changes, capture: capture, first: true, expired: func(err error) error { return err }}, hold, func(frame *image.RGBA) (bool, error) {
			return frame.Pix[0] == 1, nil
		})
		mu.Lock()
		defer mu.Unlock()
		return since, last, err
	}
	start := time.Now()
	if since, _, err := run(0, time.Second, []bool{true}, 0); err != nil || since.Before(start) {
		t.Fatal("an immediate match without a hold", since, err)
	}
	since, last, err := run(60*time.Millisecond, 2*time.Second, []bool{true, false, true}, 20*time.Millisecond)
	if err != nil || since.Before(last) || time.Since(since) < 60*time.Millisecond {
		t.Fatal("the hold did not restart after the frame stopped matching", since, last, err)
	}
	if _, _, err := run(80*time.Millisecond, 300*time.Millisecond, []bool{true, false, true, false, true, false, true, false, true, false, true, false}, 20*time.Millisecond); err == nil {
		t.Fatal("a match interrupted every 40ms held for 80ms")
	}
}

// TestScreenWaitTimeoutSaysHowCloseItCame proves a wait.screen that times out
// on a capture of the right size reports the smallest share of changed pixels
// it saw and what the application last wrote, so a near miss reads apart from
// a screen that never came.
func TestScreenWaitTimeoutSaysHowCloseItCame(t *testing.T) {
	suite, options := makeSpec(t)
	suite.Scenarios[0].Steps = []spec.Step{{Wait: &spec.Wait{Screen: "expanded", Timeout: dur("100ms")}}, {Shot: &spec.Shot{Name: "expanded"}}}
	if err := savePNG(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "expanded.png"), painted(color.RGBA{G: 255, A: 255})); err != nil {
		t.Fatal(err)
	}
	device := newFake()
	device.Output()
	if _, err := device.output.Write([]byte("decoding photo.heic\n")); err != nil {
		t.Fatal(err)
	}
	r := runFake(t, suite, options, device)
	for _, want := range []string{"wait.screen expanded:", "the closest capture had 100% changed, more than 0.05%", `the application's output ends with "decoding photo.heic\n"`} {
		if !strings.Contains(r.Error, want) {
			t.Errorf("error %q, want %q", r.Error, want)
		}
	}
}

// captureSchedule records when the engine asks for a frame or sends input.
type captureSchedule struct {
	driver.Driver
	start time.Time
	calls []string
}

func (d *captureSchedule) note(call string) {
	d.calls = append(d.calls, fmt.Sprintf("%s@%d", call, time.Since(d.start).Milliseconds()))
}

func TestStaleEvidencePreservesCaptureSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		suite, options := makeSpec(t)
		// The mismatching shot waits for a late reaction until the input's
		// settling timeout ends; a short one keeps the schedule short. It
		// falls between the 1 ms polls, so the deadline never ties a poll.
		suite.Settling.Timeout = dur("5.5ms")
		fake := newFake()
		defer close(fake.changes)
		e := execution{suite: suite, app: suite.App, frames: frames{size: [2]int(suite.App.Size)},
			settling: suite.Settling.Settle(), evidence: evidence{dir: options.Artifacts},
			images: newApprovedImages(t.TempDir(), t.TempDir(), false)}
		d := &captureSchedule{Driver: fake, start: time.Now()}
		e.attach(d)
		for name, img := range map[string]*image.RGBA{"first": fake.frame, "next": painted(color.RGBA{R: 255, A: 255})} {
			if err := savePNG(e.images.path(name), img); err != nil {
				t.Fatal(err)
			}
		}
		steps := []spec.Step{{Shot: &spec.Shot{Name: "first"}}, {Key: new("left")}, {Shot: &spec.Shot{Name: "next"}}}
		var res result.Result
		if err := e.steps(t.Context(), steps, &res); err == nil || !strings.Contains(err.Error(), "KGO1001") {
			t.Fatalf("expected a classified mismatch, got %v", err)
		}
		// Before, shot and after at each checkpoint. Settling polls at the first
		// capture, the input damage notification and the quiet deadline. The
		// mismatching shot then polls each quiet interval for a late reaction
		// until the input's settling timeout, 5.5 ms after the input, before the
		// after frame.
		want := []string{"capture@0", "capture@0", "capture@0",
			"capture@0", "input@0", "capture@0", "capture@0", "capture@1", "capture@1",
			"capture@1", "capture@1", "capture@2", "capture@3", "capture@4", "capture@5", "capture@5"}
		if !slices.Equal(d.calls, want) {
			t.Fatalf("driver calls %v, want %v", d.calls, want)
		}
	})
}

// openingDialog shows an intermediate painted layout for 55 ms after Ctrl-F.
type openingDialog struct {
	*fakeDriver
	ready  time.Time
	active bool
	dialog *image.RGBA
}

func (d *openingDialog) SelectWindow(_ context.Context, w gui.Window) error {
	d.active = w == gui.Active
	return nil
}

func TestJEditShotWaitsForDialogLayout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		suite, err := spec.Load(filepath.Join("..", "..", "e2e", "thirdparty", "jedit.kago.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, sc := range suite.Scenarios {
			if sc.Name != "jedit-dialog" {
				continue
			}
			opts := Options{Platform: "linux-x11", Artifacts: t.TempDir()}
			base, _, _ := artifact.Layout(suite.Path, opts.Artifacts, opts.Platform, suite.Resolve(sc).App.Size, "", sc.Name)
			d := &openingDialog{fakeDriver: newFake()}
			defer close(d.changes)
			if d.dialog, err = loadPNG(filepath.Join(base, "dialog-open.png")); err != nil {
				t.Fatal(err)
			}
			if d.frame, err = loadPNG(filepath.Join(base, "dialog-closed.png")); err != nil {
				t.Fatal(err)
			}
			r := Run(t.Context(), suite, sc, func(context.Context, int, int) (driver.Driver, error) { return d, nil }, opts)
			if r.Error != "" {
				t.Fatal(r.Error)
			}
			return
		}
		t.Fatal("missing jedit-dialog scenario")
	})
}

// witnessDriver counts the captures that ask to be checked against the screen.
type witnessDriver struct {
	*fakeDriver
	checked, plain int
}

// TestOnlyShotsAskForAWitness proves that the frame a shot compares or
// approves is checked against the screen, and that settling's captures are
// not, as the check would make them late.
func TestOnlyShotsAskForAWitness(t *testing.T) {
	for _, update := range []bool{true, false} {
		suite, options := makeSpec(t)
		options.Update = update
		d := &witnessDriver{fakeDriver: newFake()}
		Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
		if d.checked != 1 || d.plain == 0 {
			t.Errorf("update %t: %d captures checked and %d plain, want 1 checked", update, d.checked, d.plain)
		}
	}
}

func (d *resizingDriver) Input(context.Context, gui.Input) error {
	d.grow()
	return nil
}

func (d *resizingDriver) Capture(context.Context) (*image.RGBA, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.grown {
		return painted(color.RGBA{G: 255, A: 255}), nil
	}
	small := frametest.Solid(4, 4, color.RGBA{R: 255, A: 255})
	small.SetRGBA(3, 3, color.RGBA{G: 255, B: 255, A: 255})
	return small, nil
}

func (d *captureSchedule) Capture(ctx context.Context) (*image.RGBA, error) {
	d.note("capture")
	return d.Driver.Capture(ctx)
}

func (d *captureSchedule) Input(ctx context.Context, in gui.Input) error {
	d.note("input")
	return d.Driver.Input(ctx, in)
}

func (d *openingDialog) Input(_ context.Context, in gui.Input) error {
	if in.Text == "ctrl-f" {
		d.ready = time.Now().Add(55 * time.Millisecond)
	}
	return nil
}

func (d *openingDialog) Capture(context.Context) (*image.RGBA, error) {
	if d.active {
		if time.Now().Before(d.ready) {
			shifted := image.NewRGBA(d.dialog.Rect)
			draw.Draw(shifted, shifted.Rect, d.dialog, image.Pt(-5, -25), draw.Src)
			return shifted, nil
		}
		return d.dialog, nil
	}
	return d.frame, nil
}

func (w *witnessDriver) Capture(ctx context.Context) (*image.RGBA, error) {
	if driver.WantsWitness(ctx) {
		w.checked++
	} else {
		w.plain++
	}
	return w.fakeDriver.Capture(ctx)
}
