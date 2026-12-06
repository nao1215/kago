package engine

import (
	"context"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/driver"
)

type fakeDriver struct {
	frame      *image.RGBA
	changes    chan struct{}
	closed     bool
	launchErr  error
	captureErr error
	launched   driver.App
}

func (f *fakeDriver) Launch(_ context.Context, a driver.App) error {
	f.launched = a
	return f.launchErr
}
func (f *fakeDriver) Resize(context.Context, int, int) error { return nil }
func (f *fakeDriver) Input(_ context.Context, in driver.Input) error {
	if in.Text == "red" {
		f.frame = solid(8, 8, color.RGBA{R: 255, A: 255})
	}
	select {
	case f.changes <- struct{}{}:
	default:
	}
	return nil
}
func (f *fakeDriver) Capture(context.Context) (*image.RGBA, error) { return f.frame, f.captureErr }
func (f *fakeDriver) Changes() <-chan struct{}                     { return f.changes }
func (f *fakeDriver) Memory(context.Context) (uint64, error)       { return 4096, nil }
func (f *fakeDriver) Close() error                                 { f.closed = true; return nil }
func newFake() *fakeDriver {
	return &fakeDriver{frame: solid(8, 8, color.RGBA{A: 255}), changes: make(chan struct{}, 1)}
}
func makeSpec(t *testing.T) (*Spec, Options) {
	t.Helper()
	dir := t.TempDir()
	spec, err := Parse(filepath.Join(dir, "case.kago.yaml"), []byte(strings.ReplaceAll(minimalSpec, "320, 240", "8, 8")))
	if err != nil {
		t.Fatal(err)
	}
	spec.Stable = Stability{Quiet: "1ms", Timeout: "1s"}
	return spec, Options{Platform: "test", Artifacts: filepath.Join(dir, "artifacts")}
}
func runFake(t *testing.T, s *Spec, o Options, f *fakeDriver) Result {
	t.Helper()
	result := Run(context.Background(), s, s.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return f, nil }, o)
	if !f.closed {
		t.Fatal("driver leaked")
	}
	if f.launched.Dir != "" {
		if _, err := os.Stat(f.launched.Dir); !os.IsNotExist(err) {
			t.Fatal("scenario work directory leaked", err)
		}
	}
	return result
}
func TestBaselineLifecycle(t *testing.T) {
	spec, options := makeSpec(t)
	missing := runFake(t, spec, options, newFake())
	if missing.Error == "" || missing.Execution {
		t.Fatal("missing baseline classification", missing)
	}
	options.Update = true
	if r := runFake(t, spec, options, newFake()); r.Error != "" {
		t.Fatal(r.Error)
	}
	options.Update = false
	if r := runFake(t, spec, options, newFake()); r.Error != "" {
		t.Fatal(r.Error)
	}
	base := filepath.Join(filepath.Dir(spec.Path), "__screens__", "test-8x8", "test")
	extra := filepath.Join(base, "obsolete.png")
	if err := savePNG(extra, solid(8, 8, color.RGBA{A: 255})); err != nil {
		t.Fatal(err)
	}
	if r := runFake(t, spec, options, newFake()); !strings.Contains(r.Error, "extra baseline") || r.Execution {
		t.Fatal(r)
	}
	options.Update = true
	if r := runFake(t, spec, options, newFake()); r.Error != "" {
		t.Fatal(r)
	}
	if _, err := os.Stat(extra); !os.IsNotExist(err) {
		t.Fatal("stale baseline not pruned")
	}
	options.Update = false
	if err := savePNG(filepath.Join(base, "initial.png"), solid(4, 4, color.RGBA{A: 255})); err != nil {
		t.Fatal(err)
	}
	if r := runFake(t, spec, options, newFake()); !strings.Contains(r.Error, "size") || r.Execution {
		t.Fatal(r)
	}
}
func TestFailureArtifactsAndMask(t *testing.T) {
	spec, options := makeSpec(t)
	options.Update = true
	if r := runFake(t, spec, options, newFake()); r.Error != "" {
		t.Fatal(r)
	}
	options.Update = false
	f := newFake()
	f.frame.SetRGBA(2, 2, color.RGBA{R: 255, A: 255})
	r := runFake(t, spec, options, f)
	if r.Error == "" || r.Execution {
		t.Fatal(r)
	}
	trace := r.Steps[0]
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
	spec.Scenarios[0].Steps[0].Shot.Masks = [][]int{{2, 2, 1, 1}}
	f = newFake()
	f.frame.SetRGBA(2, 2, color.RGBA{R: 255, A: 255})
	if r := runFake(t, spec, options, f); r.Error != "" {
		t.Fatal("masked pixel failed", r)
	}
}
func TestInputUntilAndCleanup(t *testing.T) {
	spec, options := makeSpec(t)
	options.Update = true
	f := newFake()
	f.frame = solid(8, 8, color.RGBA{R: 255, A: 255})
	if r := runFake(t, spec, options, f); r.Error != "" {
		t.Fatal(r)
	}
	options.Update = false
	key := "red"
	spec.Scenarios[0].Steps = []Step{{Key: &key}, {Wait: &Wait{Screen: "initial", Timeout: "1s"}}, {Shot: &Shot{Name: "initial"}}}
	if r := runFake(t, spec, options, newFake()); r.Error != "" || r.Steps[0].Reason != "stable after input" {
		t.Fatal(r)
	}
	spec.Scenarios[0].Steps = []Step{{Wait: &Wait{Screen: "initial", Timeout: "5ms"}}}
	if r := runFake(t, spec, options, newFake()); r.Error == "" || r.Execution {
		t.Fatal("until timeout classification", r)
	}
	f = newFake()
	f.launchErr = errors.New("launch failed")
	if r := runFake(t, spec, options, f); !r.Execution {
		t.Fatal(r)
	}
	f = newFake()
	f.captureErr = errors.New("capture failed")
	if r := runFake(t, spec, options, f); !r.Execution {
		t.Fatal(r)
	}
}
func TestSetupExpansion(t *testing.T) {
	spec, options := makeSpec(t)
	spec.App.Files = map[string]string{"config/session": "path {{work}}"}
	spec.App.Env = map[string]string{"DATA": "{{work}}/data"}
	options.Update = true
	f := newFake()
	r := runFake(t, spec, options, f)
	if r.Error != "" {
		t.Fatal(r)
	}
	if !strings.HasSuffix(f.launched.Env["DATA"], "/data") || strings.Contains(f.launched.Env["DATA"], "{{work}}") {
		t.Fatal(f.launched.Env)
	}
	spec.App.Files = map[string]string{"../escape": "invalid"}
	if r := Run(context.Background(), spec, spec.Scenarios[0], nil, options); !r.Execution {
		t.Fatal("setup path escaped")
	}
}

func TestKeepShotsOnApprovalAndComparison(t *testing.T) {
	spec, options := makeSpec(t)
	options.KeepShots = true
	for _, update := range []bool{true, false} {
		options.Update = update
		r := runFake(t, spec, options, newFake())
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

func TestDebugStepFrames(t *testing.T) {
	spec, options := makeSpec(t)
	options.Update = true
	options.DebugSteps = true
	key := "red"
	spec.Scenarios[0].Steps = []Step{{Key: &key}, {Shot: &Shot{Name: "red"}}}
	r := runFake(t, spec, options, newFake())
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	trace := r.Steps[0]
	before, err := loadPNG(filepath.Join(options.Artifacts, trace.DebugBefore))
	if err != nil {
		t.Fatal(err)
	}
	after, err := loadPNG(filepath.Join(options.Artifacts, trace.DebugAfter))
	if err != nil {
		t.Fatal(err)
	}
	if before.RGBAAt(0, 0).R != 0 || after.RGBAAt(0, 0).R != 255 {
		t.Fatal("debug frames do not bracket the input")
	}
	if trace.InputDuration <= 0 || trace.WaitDuration <= 0 || trace.CaptureDuration <= 0 {
		t.Fatalf("missing phase timings: %+v", trace)
	}
	options.DebugSteps = false
	r = runFake(t, spec, options, newFake())
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	if r.Steps[0].DebugBefore != "" || r.Steps[0].DebugAfter != "" {
		t.Fatal("debug images enabled without request")
	}
}
