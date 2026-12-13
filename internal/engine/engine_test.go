package engine

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/spec"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
)

type fakeDriver struct {
	frame      *image.RGBA
	changes    chan struct{}
	closed     bool
	launchErr  error
	captureErr error
	launched   driver.App
	launchHook func(driver.App)
	// output is what the application wrote.
	output *process.Log
	// scale is the display scale the fake reports; zero is unscaled.
	scale driver.Scale
}

func (f *fakeDriver) Scale() driver.Scale { return f.scale }

func (f *fakeDriver) Launch(_ context.Context, a driver.App) error {
	f.launched = a
	if f.launchHook != nil {
		f.launchHook(a)
	}
	return f.launchErr
}
func (f *fakeDriver) Input(_ context.Context, in driver.Input) error {
	if in.Text == "red" {
		f.frame = painted(color.RGBA{R: 255, A: 255})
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
func (f *fakeDriver) Output() (string, <-chan struct{}) {
	if f.output == nil {
		f.output = process.NewLog()
	}
	return f.output.String(), f.output.Changed
}
func (f *fakeDriver) Close() error { f.closed = true; return nil }

// AwaitInputRead returns at once: the fake applies input when it receives it.
func (f *fakeDriver) AwaitInputRead(context.Context) error { return nil }

// ActiveClient reports no activated window.
func (f *fakeDriver) ActiveClient() uint64 { return 0 }

// SelectWindow accepts only the subject; selectingDriver adds the active client.
func (f *fakeDriver) SelectWindow(_ context.Context, target driver.Window) error {
	if target == driver.Active {
		return fmt.Errorf("fake driver has no window: %s", target)
	}
	return nil
}

// Stop cannot wait for an exit, so the fake leaves the application to Close.
func (f *fakeDriver) Stop(context.Context, time.Duration) (driver.Exit, error) {
	return driver.Exit{}, errors.ErrUnsupported
}

const minimalSpec = `version: "1"
app: {command: app, size: [320, 240]}
scenarios:
  - name: test
    steps:
      - shot: initial
`

// newFake shows a painted window: launch waits while a window is blank.
func newFake() *fakeDriver {
	return &fakeDriver{frame: painted(color.RGBA{A: 255}), changes: make(chan struct{}, 1)}
}

// painted returns an 8x8 frame of c with a contrasting corner pixel, so it is not blank.
func painted(c color.RGBA) *image.RGBA {
	frame := solid(8, 8, c)
	frame.SetRGBA(7, 7, color.RGBA{R: ^c.R, G: ^c.G, B: ^c.B, A: 255})
	return frame
}

// blankFake shows a uniform window; launch waits for its short settling timeout.
func blankFake(suite *spec.Spec, c color.RGBA) *fakeDriver {
	suite.Settling.Timeout = dur("50ms")
	f := newFake()
	f.frame = solid(8, 8, c)
	return f
}
func makeSpec(t *testing.T) (*spec.Spec, Options) {
	t.Helper()
	dir := t.TempDir()
	suite, err := spec.Parse(filepath.Join(dir, "case.kago.yaml"), []byte(strings.ReplaceAll(minimalSpec, "320, 240", "8, 8")))
	if err != nil {
		t.Fatal(err)
	}
	suite.Settling = spec.Settling{StableFor: dur("1ms"), Timeout: dur("1s")}
	suite.Scenarios[0].Steps[0].Shot.AllowBlank = true
	return suite, Options{Platform: "test", Artifacts: filepath.Join(dir, "artifacts")}
}
func runFake(t *testing.T, s *spec.Spec, o Options, f *fakeDriver) Result {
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
func TestInputUntilAndCleanup(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	f := newFake()
	f.frame = painted(color.RGBA{R: 255, A: 255})
	if r := runFake(t, suite, options, f); r.Error != "" || r.SnapshotsUpdated != 1 {
		t.Fatal(r)
	}
	options.Update = false
	key := "red"
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key}, {Wait: &spec.Wait{Screen: "initial", Timeout: dur("1s")}}, {Shot: &spec.Shot{AllowBlank: true, Name: "initial"}}}
	if r := runFake(t, suite, options, newFake()); r.Error != "" || r.Steps[0].Reason != "stable after input" || r.SnapshotsUpdated != 0 {
		t.Fatal(r)
	}
	suite.Scenarios[0].Steps = []spec.Step{{Wait: &spec.Wait{Screen: "initial", Timeout: dur("5ms")}}}
	if r := runFake(t, suite, options, newFake()); r.Error == "" || r.Execution {
		t.Fatal("until timeout classification", r)
	}
	f = newFake()
	f.launchErr = errors.New("launch failed")
	if r := runFake(t, suite, options, f); !r.Execution {
		t.Fatal(r)
	}
	f = newFake()
	f.captureErr = errors.New("capture failed")
	if r := runFake(t, suite, options, f); !r.Execution {
		t.Fatal(r)
	}
}
func TestDebugStepFrames(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	options.DebugSteps = true
	key := "red"
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key}, {Shot: &spec.Shot{AllowBlank: true, Name: "red"}}}
	r := runFake(t, suite, options, newFake())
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
	r = runFake(t, suite, options, newFake())
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	if r.Steps[0].DebugBefore != "" || r.Steps[0].DebugAfter != "" {
		t.Fatal("debug images enabled without request")
	}
}

func TestFailedStepWritesItsFlightRecording(t *testing.T) {
	suite, options := makeSpec(t)
	key := "red"
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key}, {Shot: &spec.Shot{AllowBlank: true, Name: "unapproved"}}}
	r := runFake(t, suite, options, newFake())
	if r.Error == "" {
		t.Fatal("a shot without an approved image passed")
	}
	if r.Steps[0].Flight != "" {
		t.Fatalf("a passing step wrote a recording: %s", r.Steps[0].Flight)
	}
	failed := r.Steps[len(r.Steps)-1]
	if failed.Flight == "" {
		t.Fatal("the failed step has no recording")
	}
	dir := filepath.Dir(filepath.Join(options.Artifacts, failed.Flight))
	// #nosec G304 -- The recording is inside the test's artifacts.
	timeline, err := os.ReadFile(filepath.Join(dir, "timeline.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	// The recording starts with the step before, so it holds the key.
	for _, want := range []string{`"kind":"input sent"`, `"text":"red"`, `"kind":"capture"`} {
		if !strings.Contains(string(timeline), want) {
			t.Fatalf("the timeline lacks %s:\n%s", want, timeline)
		}
	}
	for _, name := range []string{"index.html", "state.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	frames, err := filepath.Glob(filepath.Join(dir, "frame-*.png"))
	if err != nil || len(frames) < 2 {
		t.Fatalf("frames %v, %v: want the frames before and after the key", frames, err)
	}
}

type selectingDriver struct {
	*fakeDriver
	selected []driver.Window
}

func (f *selectingDriver) SelectWindow(_ context.Context, target driver.Window) error {
	f.selected = append(f.selected, target)
	pixel := color.RGBA{R: 20, A: 255}
	if target == "active" {
		pixel = color.RGBA{G: 80, A: 255}
	}
	f.frame = painted(pixel)
	return nil
}

func TestStepWindowSelectionDoesNotLeak(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	suite.Scenarios[0].Steps = []spec.Step{{Shot: &spec.Shot{AllowBlank: true, Name: "subject"}}, {Window: "active", Shot: &spec.Shot{AllowBlank: true, Name: "secondary"}}, {Shot: &spec.Shot{AllowBlank: true, Name: "subject-again"}}}
	device := &selectingDriver{fakeDriver: newFake()}
	result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
	if result.Error != "" {
		t.Fatal(result.Error)
	}
	if !slices.Equal(device.selected, []driver.Window{"", driver.Active, "", ""}) {
		t.Fatal("window selection persisted", device.selected)
	}
	base := filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", suite.Scenarios[0].Name)
	for name, green := range map[string]uint8{"subject": 0, "secondary": 80, "subject-again": 0} {
		frame, err := loadPNG(filepath.Join(base, name+".png"))
		if err != nil || frame.RGBAAt(1, 1).G != green {
			t.Fatalf("%s selected wrong frame: %v", name, err)
		}
	}
	if result := runFake(t, suite, options, newFake()); !result.Execution || !strings.Contains(result.Error, "has no window: active") {
		t.Fatal(result)
	}
}

// lateReader is an application that reads its input only when the driver's
// fence waits for it, later than the quiet interval of the settling wait. With
// refocus, reading the input activates another client and the application
// repaints its inactive state only when the next fence waits for it. With
// restless, every fence activates another client, as a window manager that
// keeps moving focus does.
type lateReader struct {
	*fakeDriver
	refocus  bool
	restless bool
	fences   int
	active   uint64
}

func (l *lateReader) Input(context.Context, driver.Input) error { return nil }

func (l *lateReader) ActiveClient() uint64 { return l.active }

func (l *lateReader) AwaitInputRead(context.Context) error {
	l.fences++
	if l.restless {
		l.active++
	}
	switch {
	case l.fences == 1:
		l.frame = painted(color.RGBA{R: 255, A: 255})
		if l.refocus {
			l.active = 2
		}
	case l.refocus && l.fences == 2:
		l.frame = painted(color.RGBA{R: 255, G: 255, A: 255})
	}
	return nil
}

func TestSettlingAfterInputWaitsForTheApplicationToReadIt(t *testing.T) {
	for _, test := range []struct {
		name     string
		refocus  bool
		restless bool
		fences   int
		green    uint8
	}{
		{"input read late", false, false, 1, 0},
		{"activation changed while settling", true, false, 2, 255},
		{"activation keeps changing", false, true, activationRounds, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := makeSpec(t)
			options.Update = true
			key := "x"
			suite.Scenarios[0].Steps = []spec.Step{{Key: &key}, {Shot: &spec.Shot{Name: "typed"}}}
			device := &lateReader{fakeDriver: newFake(), refocus: test.refocus, restless: test.restless, active: 1}
			result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
			if result.Error != "" {
				t.Fatal(result.Error)
			}
			frame, err := loadPNG(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", suite.Scenarios[0].Name, "typed.png"))
			if err != nil {
				t.Fatal(err)
			}
			if device.fences != test.fences || frame.RGBAAt(1, 1) != (color.RGBA{R: 255, G: test.green, A: 255}) {
				t.Fatalf("fenced %d times, shot %v: the shot was taken before the application read the input or its focus change", device.fences, frame.RGBAAt(1, 1))
			}
		})
	}
}

func TestDriverOperationTimeout(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	suite.App.Timeout = dur("45s")
	suite.App.WindowTitle = new("^Example$")
	device := newFake()
	result := Run(context.Background(), suite, suite.Scenarios[0], func(ctx context.Context, _, _ int) (driver.Driver, error) {
		if got := driver.OperationTimeout(ctx); got != 45*time.Second {
			t.Fatalf("driver timeout %s", got)
		}
		if _, bounded := ctx.Deadline(); bounded {
			t.Fatal("operation timeout bounds process lifetime")
		}
		return device, nil
	}, options)
	if result.Error != "" {
		t.Fatal(result.Error)
	}
}

func TestExecutionErrorSize(t *testing.T) {
	minimum := fmt.Errorf("window discovery: %w", &driver.SizeError{Requested: [2]int{320, 240}, Observed: [2]int{320, 240}, Minimum: [2]int{400, 300}, Hint: "WM_NORMAL_HINTS"})
	unsettled := &driver.SizeError{Requested: [2]int{320, 240}, Observed: [2]int{640, 200}, Err: context.DeadlineExceeded}
	for err, wants := range map[error][]string{
		minimum:   {"KGO4005: window discovery: requested 320x240, observed client 320x240; WM_NORMAL_HINTS minimum 400x300; raise app.size to at least [400, 300] (kago explain KGO4005)"},
		unsettled: {"KGO4005: window size did not settle: got 640x200, want 320x240", "raise app.size to at least [640, 240] or check application sizing constraints"},
	} {
		got := executionError(err)
		if code, _ := diag.Of(got); code != diag.WindowSize {
			t.Fatalf("%v classified as %v", err, code)
		}
		for _, want := range wants {
			if !strings.Contains(got.Error(), want) {
				t.Fatalf("missing %q in %q", want, got)
			}
		}
	}
	if !errors.Is(executionError(unsettled), context.DeadlineExceeded) {
		t.Fatal("lost the deadline")
	}
	coded := diag.BlankCapture.Errorf("blank")
	if got := executionError(coded); !errors.Is(got, coded) || got.Error() != coded.Error() {
		t.Fatal("recoded a diagnostic", got)
	}
	if code, _ := diag.Of(executionError(errors.New("x"))); code != diag.Execution {
		t.Fatal("plain error not an execution diagnostic")
	}
}

// TestStepStableForReplacesQuietInterval proves an input step's stable_for
// replaces the settling quiet interval for that input only: the application
// repaints after a pause longer than the suite's interval. The pause leaves a
// loaded runner half a second to reach the shot after the suite's interval.
func TestStepStableForReplacesQuietInterval(t *testing.T) {
	for _, test := range []struct {
		quiet string
		red   bool
	}{{"", false}, {"800ms", true}} {
		suite, options := makeSpec(t)
		suite.Settling.Timeout = dur("5s")
		options.Update = true
		key := "load"
		step := spec.Step{Key: &key}
		if test.quiet != "" {
			step.StableFor = dur(test.quiet)
		}
		suite.App.Env = map[string]string{"READY": "${workdir}/ready"}
		suite.Scenarios[0].Steps = []spec.Step{step, {Shot: &spec.Shot{Name: "loaded"}}}
		device := &busyApp{fakeDriver: newFake(), work: 500 * time.Millisecond}
		result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
		if result.Error != "" {
			t.Fatal(result.Error)
		}
		frame, err := loadPNG(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", suite.Scenarios[0].Name, "loaded.png"))
		if err != nil {
			t.Fatal(err)
		}
		if red := frame.RGBAAt(1, 1).R == 255; red != test.red {
			t.Fatalf("stable_for %q: captured red=%t, want %t", test.quiet, red, test.red)
		}
	}
}

// dur parses a test duration literal.
// rects builds mask rectangles of integers.
func rects(rectangles ...[]int) spec.Rectangles {
	out := make(spec.Rectangles, len(rectangles))
	for i, r := range rectangles {
		for _, v := range r {
			out[i] = append(out[i], spec.Coordinate{Value: v})
		}
	}
	return out
}

func dur(text string) spec.Duration {
	var d spec.Duration
	if err := d.UnmarshalJSON([]byte(strconv.Quote(text))); err != nil {
		panic(err)
	}
	return d
}

// TestTypeExpandsReferences checks that typed text is expanded before
// delivery and that an unset reference fails the run before it is typed.
func TestTypeExpandsReferences(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	text := "${env:KAGO_TEST_TYPE_TEXT}"
	suite.Scenarios[0].Steps = []spec.Step{{Type: &text}, {Shot: &spec.Shot{AllowBlank: true, Name: "typed"}}}
	t.Setenv("KAGO_TEST_TYPE_TEXT", "red")
	f := newFake()
	if r := runFake(t, suite, options, f); r.Error != "" {
		t.Fatal(r.Error)
	}
	if f.frame.RGBAAt(0, 0).R != 255 {
		t.Fatal("the driver received the reference instead of its value")
	}
	if err := os.Unsetenv("KAGO_TEST_TYPE_TEXT"); err != nil {
		t.Fatal(err)
	}
	if err := CheckRun([]*spec.Spec{suite}); !strings.Contains(fmt.Sprint(err), "KAGO_TEST_TYPE_TEXT") {
		t.Fatalf("unset reference accepted: %v", err)
	}
}

// failingDriver is a fakeDriver whose teardown, memory sample or captures
// after the first input fail.
type failingDriver struct {
	*fakeDriver
	closeErr, memoryErr, captureAfterInput error
}

func (d *failingDriver) Input(ctx context.Context, in driver.Input) error {
	if d.captureAfterInput != nil {
		d.captureErr = d.captureAfterInput
	}
	return d.fakeDriver.Input(ctx, in)
}
func (d *failingDriver) Close() error { d.closed = true; return d.closeErr }
func (d *failingDriver) Memory(ctx context.Context) (uint64, error) {
	if d.memoryErr != nil {
		return 0, d.memoryErr
	}
	return d.fakeDriver.Memory(ctx)
}

// TestRunPassesAnApplicationThatQuits runs a last step that makes the
// application quit: the frame after it finds no window, and the final memory
// sample no process, and neither fails the scenario.
func TestRunPassesAnApplicationThatQuits(t *testing.T) {
	noSettle := false
	key := "q"
	suite, options := makeSpec(t)
	options.Update = true
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key, AfterInput: &noSettle}}
	device := &failingDriver{fakeDriver: newFake(), captureAfterInput: driver.Exited("application exited without a window", nil), memoryErr: driver.ErrExited}
	result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
	if result.Error != "" || result.RSSEnd != nil {
		t.Fatalf("a quitting application failed the scenario: %+v", result)
	}
	if len(result.Steps) != 1 || result.Steps[0].After != "" {
		t.Fatalf("the step has an after frame of a quit application: %+v", result.Steps)
	}
}

// TestRunReportsDriverFailures proves each driver failure around the steps
// fails the scenario as an execution error that names it, and a failed
// teardown is added to the error of the step that failed first.
func TestRunReportsDriverFailures(t *testing.T) {
	noSettle := false
	key := "x"
	for _, test := range []struct {
		name    string
		device  *failingDriver
		factory error
		steps   []spec.Step
		want    []string
	}{
		{name: "display start", factory: errors.New("compositor exited"), want: []string{"compositor exited"}},
		{name: "teardown", device: &failingDriver{closeErr: errors.New("close failed")}, want: []string{"close failed"}},
		{name: "teardown after a failed step", device: &failingDriver{closeErr: errors.New("close failed"), captureAfterInput: errors.New("capture failed")}, steps: []spec.Step{{Key: &key, AfterInput: &noSettle}}, want: []string{"trace capture: capture failed", "close failed"}},
		{name: "final memory sample", device: &failingDriver{memoryErr: errors.New("no such process")}, want: []string{"no such process"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := makeSpec(t)
			options.Update = true
			if test.steps != nil {
				suite.Scenarios[0].Steps = test.steps
			}
			if test.device != nil {
				test.device.fakeDriver = newFake()
			}
			result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) {
				if test.factory != nil {
					return nil, test.factory
				}
				return test.device, nil
			}, options)
			if !result.Execution {
				t.Fatalf("not an execution error: %+v", result)
			}
			for _, want := range test.want {
				if !strings.Contains(result.Error, want) {
					t.Errorf("%q lacks %q", result.Error, want)
				}
			}
			if test.device != nil && !test.device.closed {
				t.Fatal("driver leaked")
			}
		})
	}
}

// TestRunStopsWhenCanceled proves a canceled run executes no further step.
func TestRunStopsWhenCanceled(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	ctx, cancel := context.WithCancel(context.Background())
	f := newFake()
	f.launchHook = func(driver.App) { cancel() }
	result := Run(ctx, suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return f, nil }, options)
	if !strings.Contains(result.Error, context.Canceled.Error()) || len(result.Steps) != 0 || result.SnapshotsUpdated != 0 {
		t.Fatalf("canceled run: %+v", result)
	}
}

// TestRunKeepsTheFirstFailureBeforeCleanupFailures proves a failed teardown
// never replaces the scenario's first failure: the error starts with that
// failure, keeps its diagnostic code and its class, which decides between
// exit code 1 (assertion) and 4 (execution error), and lists each cleanup
// failure on a line of its own. Without an earlier failure the cleanup
// failure is the scenario's failure.
func TestRunKeepsTheFirstFailureBeforeCleanupFailures(t *testing.T) {
	exitCode := func(r Result) int {
		if r.Execution {
			return 4
		}
		return 1
	}
	for _, test := range []struct {
		name   string
		update bool
		blank  bool
		lock   bool
		want   func(dir, work string) string
		exit   int
	}{
		{name: "passing scenario", update: true, want: func(string, string) string {
			return "KGO4002: close failed (kago explain KGO4002)"
		}, exit: 4},
		{name: "assertion", want: func(dir, _ string) string {
			return "baseline initial: open " + filepath.Join(dir, "__screens__", "test-8x8", "test", "initial.png") + ": no such file or directory\ncleanup: close failed"
		}, exit: 1},
		{name: "coded execution error", update: true, blank: true, want: func(string, string) string {
			return "KGO4003: shot initial is uniform; inspect " + filepath.Join("test", "initial-actual.png") + " (kago explain KGO4003)\ncleanup: close failed"
		}, exit: 4},
		{name: "workdir removal", update: true, lock: true, want: func(_, work string) string {
			return "KGO4002: unlinkat " + filepath.Join(work, "locked", "file") + ": permission denied (kago explain KGO4002)"
		}, exit: 4},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := makeSpec(t)
			options.Update = test.update
			device := &failingDriver{fakeDriver: newFake(), closeErr: errors.New("close failed")}
			if test.blank {
				device.fakeDriver = blankFake(suite, color.RGBA{A: 255})
				suite.Scenarios[0].Steps[0].Shot.AllowBlank = false
			}
			if test.lock {
				device.closeErr = nil
				// A directory without write permission keeps its file, so removing the workdir fails.
				device.launchHook = func(a driver.App) {
					locked := filepath.Join(a.Dir, "locked")
					if err := os.MkdirAll(locked, 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(locked, "file"), nil, 0o600); err != nil {
						t.Fatal(err)
					}
					// #nosec G302 -- The directory must lack write permission to fail the removal.
					if err := os.Chmod(locked, 0o500); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() {
						// #nosec G302 -- Restores the permission so the test can remove the workdir.
						if err := os.Chmod(locked, 0o700); err != nil {
							t.Error(err)
						}
						if err := os.RemoveAll(a.Dir); err != nil {
							t.Error(err)
						}
					})
				}
			}
			r := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
			if want := test.want(filepath.Dir(suite.Path), device.launched.Dir); r.Error != want {
				t.Errorf("error\n%q\nwant\n%q", r.Error, want)
			}
			if got := exitCode(r); got != test.exit {
				t.Errorf("exit code %d, want %d", got, test.exit)
			}
		})
	}
}

// hidingDriver is an application whose key opens a wizard that hides the
// subject. A capture of the hidden subject that may wait does wait, until
// its context ends, as a driver waits for a window to map; one that may not
// wait reports the window unavailable.
type hidingDriver struct {
	*fakeDriver
	hidden, active bool
}

func (h *hidingDriver) Input(context.Context, driver.Input) error {
	h.hidden = true
	return nil
}

func (h *hidingDriver) SelectWindow(_ context.Context, target driver.Window) error {
	h.active = target == driver.Active
	return nil
}

func (h *hidingDriver) Capture(ctx context.Context) (*image.RGBA, error) {
	if !h.hidden || h.active {
		return h.frame, nil
	}
	if !driver.WaitsForWindow(ctx) {
		return nil, driver.ErrWindowUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, driver.OperationTimeout(ctx))
	defer cancel()
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestTraceCaptureDoesNotWaitForAHiddenWindow proves the after-step trace
// frame of an input that hides the subject is left out instead of waiting
// for the subject, so the next step can select the wizard, and that a shot
// of the hidden subject still waits for it.
func TestTraceCaptureDoesNotWaitForAHiddenWindow(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	suite.App.Timeout = dur("300ms")
	key, off := "x", false
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key, AfterInput: &off}, {Window: driver.Active, Shot: &spec.Shot{Name: "wizard"}}}
	run := func() Result {
		return Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) {
			return &hidingDriver{fakeDriver: newFake()}, nil
		}, options)
	}
	r := run()
	if r.Error != "" || len(r.Steps) != 2 || r.Steps[0].After != "" || r.Steps[1].After == "" {
		t.Fatalf("trace capture of the hidden subject: %+v", r)
	}
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key, AfterInput: &off}, {Shot: &spec.Shot{Name: "subject"}}}
	if r := run(); r.Error == "" {
		t.Fatalf("a shot of the hidden subject did not wait for it: %+v", r)
	}
}

// TestBurstSendsInputsWithoutWaiting proves a burst waits for app.idle once,
// before its first input, and sends the rest while the application says busy:
// load makes the application busy for the work, and the inputs after it in
// the burst arrive within that time. The burst is one step that settles once.
func TestBurstSendsInputsWithoutWaiting(t *testing.T) {
	work := 300 * time.Millisecond
	suite, options := readySpec(t)
	suite.App.Idle.StableFor = dur("20ms")
	suite.App.Idle.Timeout = dur("10s")
	load, other, typed := "load", "other", "ab"
	suite.Scenarios[0].Steps = []spec.Step{
		{Burst: []spec.Burst{{Key: &load}, {Key: &other}, {Type: &typed}}},
		{Shot: &spec.Shot{Name: "loaded"}},
	}
	device := &busyApp{fakeDriver: newFake(), work: work, idle: true}
	result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
	if err := device.idleWriteError(); err != nil {
		t.Fatal(err)
	}
	if result.Error != "" {
		t.Fatal(result.Error)
	}
	if len(device.inputs) != 3 || device.busyInputs != 2 {
		t.Fatalf("%d inputs, %d of them while busy; want 3 and the 2 after load", len(device.inputs), device.busyInputs)
	}
	if gap := device.inputs[2].Sub(device.inputs[0]); gap >= work {
		t.Fatalf("the burst's last input came %s after its first, not before the %s work ended", gap, work)
	}
	if len(result.Steps) != 2 || result.Steps[0].Reason != "stable after input" {
		t.Fatalf("steps %+v, want the burst as one settled step and the shot", result.Steps)
	}
}
