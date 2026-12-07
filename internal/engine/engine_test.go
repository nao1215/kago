package engine

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/spec"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
)

type fakeDriver struct {
	frame      *image.RGBA
	changes    chan struct{}
	closed     bool
	launchErr  error
	captureErr error
	launched   driver.App
	launchHook func(driver.App)
}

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
func (f *fakeDriver) Close() error                                 { f.closed = true; return nil }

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
	if err := savePNG(extra, solid(8, 8, color.RGBA{A: 255})); err != nil {
		t.Fatal(err)
	}
	if r := runFake(t, suite, options, newFake()); !strings.Contains(r.Error, "extra baseline") || r.Execution {
		t.Fatal(r)
	}
	options.Update = true
	if r := runFake(t, suite, options, newFake()); r.Error != "" {
		t.Fatal(r)
	}
	if _, err := os.Stat(extra); !os.IsNotExist(err) {
		t.Fatal("stale baseline not pruned")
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
func TestInputUntilAndCleanup(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	f := newFake()
	f.frame = painted(color.RGBA{R: 255, A: 255})
	if r := runFake(t, suite, options, f); r.Error != "" {
		t.Fatal(r)
	}
	options.Update = false
	key := "red"
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key}, {Wait: &spec.Wait{Screen: "initial", Timeout: dur("1s")}}, {Shot: &spec.Shot{AllowBlank: true, Name: "initial"}}}
	if r := runFake(t, suite, options, newFake()); r.Error != "" || r.Steps[0].Reason != "stable after input" {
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
func TestSetupExpansion(t *testing.T) {
	suite, options := makeSpec(t)
	suite.App.Fixtures = []spec.Fixture{{Path: "config/session", Content: "path ${workdir}"}}
	suite.App.Env = map[string]string{"DATA": "${workdir}/data"}
	options.Update = true
	f := newFake()
	r := runFake(t, suite, options, f)
	if r.Error != "" {
		t.Fatal(r)
	}
	if !strings.HasSuffix(f.launched.Env["DATA"], "/data") || strings.Contains(f.launched.Env["DATA"], "${workdir}") {
		t.Fatal(f.launched.Env)
	}
	suite.App.Fixtures = []spec.Fixture{{Path: "/escape", Content: "invalid"}}
	if r := Run(context.Background(), suite, suite.Scenarios[0], nil, options); !r.Execution {
		t.Fatal("setup path escaped")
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
	if result := runFake(t, suite, options, newFake()); !result.Execution || !strings.Contains(result.Error, "does not support window: active") {
		t.Fatal(result)
	}
}

// lateReader is an application that reads its input only when the driver's
// fence waits for it, later than the quiet interval of the settling wait. With
// refocus, reading the input activates another client and the application
// repaints its inactive state only when the next fence waits for it.
type lateReader struct {
	*fakeDriver
	refocus bool
	fences  int
	active  uint64
}

func (l *lateReader) Input(context.Context, driver.Input) error { return nil }

func (l *lateReader) ActiveClient() uint64 { return l.active }

func (l *lateReader) AwaitInputRead(context.Context) error {
	l.fences++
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
		name    string
		refocus bool
		fences  int
		green   uint8
	}{
		{"input read late", false, 1, 0},
		{"activation changed while settling", true, 2, 255},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := makeSpec(t)
			options.Update = true
			key := "x"
			suite.Scenarios[0].Steps = []spec.Step{{Key: &key}, {Shot: &spec.Shot{Name: "typed"}}}
			device := &lateReader{fakeDriver: newFake(), refocus: test.refocus, active: 1}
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

func TestDriverOperationTimeout(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	suite.App.Timeout = dur("45s")
	suite.App.WindowTitle = "^Example$"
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

func TestStartupFailureRetainsLastFrame(t *testing.T) {
	suite, options := makeSpec(t)
	suite.Settling = spec.Settling{StableFor: dur("1s"), Timeout: dur("5ms")}
	result := runFake(t, suite, options, newFake())
	if !strings.Contains(result.Error, "unstable-actual.png") {
		t.Fatal(result.Error)
	}
	if _, err := loadPNG(filepath.Join(options.Artifacts, "test", "unstable-actual.png")); err != nil {
		t.Fatal(err)
	}
}

// paintingDriver presents a blank window until its first frame arrives later.
type paintingDriver struct {
	fakeDriver
	mu      sync.Mutex
	painted bool
}

func (p *paintingDriver) Launch(ctx context.Context, a driver.App) error {
	time.AfterFunc(50*time.Millisecond, func() {
		p.mu.Lock()
		p.painted = true
		p.mu.Unlock()
		// A pending notification already wakes the waiter; never block this goroutine.
		select {
		case p.changes <- struct{}{}:
		default:
		}
	})
	return p.fakeDriver.Launch(ctx, a)
}

func (p *paintingDriver) Capture(context.Context) (*image.RGBA, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	frame := solid(8, 8, color.RGBA{A: 255})
	if p.painted {
		frame.SetRGBA(3, 3, color.RGBA{R: 255, A: 255})
	}
	return frame, nil
}

func TestLaunchWaitsForFirstPaint(t *testing.T) {
	suite, options := makeSpec(t)
	suite.Settling = spec.Settling{StableFor: dur("10ms"), Timeout: dur("30s")}
	suite.Scenarios[0].Steps[0].Shot.AllowBlank = false
	options.Update = true
	p := &paintingDriver{fakeDriver: fakeDriver{changes: make(chan struct{}, 1)}}
	result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return p, nil }, options)
	if result.Error != "" {
		t.Fatal(result.Error)
	}
}

func TestLaunchSkipsPaintWaitForAllowedBlankStart(t *testing.T) {
	suite, options := makeSpec(t)
	f := blankFake(suite, color.RGBA{A: 255})
	suite.Settling.Timeout = dur("30s")
	options.Update = true
	start := time.Now()
	if r := runFake(t, suite, options, f); r.Error != "" {
		t.Fatal(r.Error)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("a blank start screen allowed by the first shot waited for the settling timeout")
	}
}

// failingAtDeadline blocks its first capture until the caller's deadline, then
// fails for another reason; later captures succeed.
type failingAtDeadline struct {
	fakeDriver
	failed bool
}

func (f *failingAtDeadline) Capture(ctx context.Context) (*image.RGBA, error) {
	if f.failed {
		return f.frame, nil
	}
	f.failed = true
	<-ctx.Done()
	return nil, errors.New("display connection lost")
}

func TestLaunchPaintWaitKeepsCaptureErrors(t *testing.T) {
	suite, options := makeSpec(t)
	suite.Settling.Timeout = dur("20ms")
	f := &failingAtDeadline{fakeDriver: *newFake()}
	result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return f, nil }, options)
	if !strings.Contains(result.Error, "display connection lost") {
		t.Fatal(result.Error)
	}
}

func TestShotRejectsResizedSubject(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	f := newFake()
	f.frame = image.NewRGBA(image.Rect(0, 0, 6, 6))
	f.frame.SetRGBA(1, 1, color.RGBA{R: 255, A: 255})
	r := runFake(t, suite, options, f)
	if !strings.Contains(r.Error, "KGO4005") || !strings.Contains(r.Error, "6x6") || !strings.Contains(r.Error, "8x8") {
		t.Fatal(r.Error)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "initial.png")); !os.IsNotExist(err) {
		t.Fatal("resized subject approved", err)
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
	if got := executionError(coded); got != coded {
		t.Fatal("recoded a diagnostic", got)
	}
	if code, _ := diag.Of(executionError(errors.New("x"))); code != diag.Execution {
		t.Fatal("plain error not an execution diagnostic")
	}
}

// TestLaunchResolvesCommandAndCwd proves the command is tokenized after
// expansion and cwd resolves in the scenario workdir, as atago's run does.
func TestLaunchResolvesCommandAndCwd(t *testing.T) {
	for cwd, want := range map[string]string{"": "", "sub": "sub", "${workdir}/sub": "sub", "/abs": "/abs"} {
		suite, options := makeSpec(t)
		suite.App.Command = `app --title "a b" --dir=${workdir} ${scenario}`
		suite.App.Cwd = cwd
		f := newFake()
		var work string
		f.launchHook = func(a driver.App) { work = a.Args[2][len("--dir="):] }
		if r := runFake(t, suite, options, f); r.Error == "" {
			t.Fatal("missing baseline must fail after launch")
		}
		if f.launched.Command != "app" || !reflect.DeepEqual(f.launched.Args[:2], []string{"--title", "a b"}) || f.launched.Args[3] != "test" {
			t.Fatalf("argv %s %q", f.launched.Command, f.launched.Args)
		}
		if want != "/abs" {
			want = filepath.Join(work, want)
		}
		if f.launched.Dir != want {
			t.Fatalf("cwd %q resolved to %q, want %q", cwd, f.launched.Dir, want)
		}
	}
	suite, options := makeSpec(t)
	suite.App.Command, suite.App.Shell = "app | tee ${workdir}/log", new(true)
	f := newFake()
	runFake(t, suite, options, f)
	if f.launched.Command != "/bin/sh" || f.launched.Args[0] != "-c" || !strings.HasPrefix(f.launched.Args[1], "app | tee /") {
		t.Fatalf("shell launch %s %q", f.launched.Command, f.launched.Args)
	}
	suite.App.Command, suite.App.Shell = "app ${env:KAGO_TEST_UNSET_X}", nil
	if r := runFake(t, suite, options, newFake()); !strings.Contains(r.Error, "KAGO_TEST_UNSET_X is not set") {
		t.Fatal(r.Error)
	}
}

// TestFixtures writes inline and copied fixtures into the workdir and rejects
// a path outside it and a missing source.
func TestFixtures(t *testing.T) {
	suite, options := makeSpec(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(suite.Path), "source.txt"), []byte("copied ${workdir}"), 0600); err != nil {
		t.Fatal(err)
	}
	suite.App.Fixtures = []spec.Fixture{{Path: "a/inline.txt", Content: "dir ${workdir}"}, {Path: "${workdir}/copy.txt", From: "source.txt"}, {Path: "empty"}}
	f := newFake()
	contents := map[string]string{}
	f.launchHook = func(a driver.App) {
		for _, name := range []string{"a/inline.txt", "copy.txt", "empty"} {
			// #nosec G304 -- The fixture lies in the scenario workdir of this test.
			data, err := os.ReadFile(filepath.Join(a.Dir, name))
			if err != nil {
				t.Error(err)
			}
			contents[name] = string(data)
		}
		contents["work"] = a.Dir
	}
	runFake(t, suite, options, f)
	if contents["a/inline.txt"] != "dir "+contents["work"] || contents["copy.txt"] != "copied ${workdir}" || contents["empty"] != "" {
		t.Fatal(contents)
	}
	for _, fixture := range []spec.Fixture{{Path: "/elsewhere", Content: "x"}, {Path: "x", From: "missing.txt"}} {
		suite.App.Fixtures = []spec.Fixture{fixture}
		if r := Run(context.Background(), suite, suite.Scenarios[0], nil, options); !r.Execution {
			t.Fatalf("%+v accepted: %v", fixture, r)
		}
	}
	for _, patch := range []string{"fixtures: [{path: ../x}]", "fixtures: [{path: x, content: a, from: b}]", "fixtures: [{content: a}]"} {
		source := strings.Replace(minimalSpec, "command: app", "command: app, "+patch, 1)
		if _, err := spec.Parse("fixtures.kago.yaml", []byte(source)); err == nil {
			t.Fatalf("%s accepted", patch)
		}
	}
}

// stoppingDriver records the stop request and exits as configured.
type stoppingDriver struct {
	*fakeDriver
	asked bool
	grace time.Duration
	exit  driver.Exit
	quit  string
}

func (d *stoppingDriver) Stop(_ context.Context, quit time.Duration) (driver.Exit, error) {
	d.asked, d.grace = quit != 0, quit
	if d.asked {
		if _, err := os.Stat(d.quit); err != nil {
			return driver.Exit{Signal: "SIGTERM"}, nil
		}
	}
	return d.exit, nil
}

func TestStop(t *testing.T) {
	run := func(suite *spec.Spec, options Options, d *stoppingDriver) Result {
		d.launchHook = func(a driver.App) { d.quit = filepath.Join(a.Dir, "busy.quit") }
		return Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
	}
	suite, options := makeSpec(t)
	options.Update = true
	graceful := &stoppingDriver{fakeDriver: newFake()}
	if r := run(suite, options, graceful); r.Error != "" || r.Forced != "" || graceful.asked {
		t.Fatalf("default stop: %+v %+v", r, graceful)
	}
	forced := &stoppingDriver{fakeDriver: newFake(), exit: driver.Exit{Signal: "SIGTERM, then SIGKILL", Request: "WM_DELETE_WINDOW", Grace: time.Second}}
	if r := run(suite, options, forced); r.Error != "" || !strings.Contains(r.Forced, "did not exit within 1s after WM_DELETE_WINDOW; kago sent SIGTERM, then SIGKILL") {
		t.Fatalf("forced stop: %+v", r)
	}
	unrequested := &stoppingDriver{fakeDriver: newFake(), exit: driver.Exit{Signal: "SIGTERM", Unrequested: true, Request: "WM_DELETE_WINDOW", Grace: time.Second}}
	if r := run(suite, options, unrequested); !strings.Contains(r.Forced, "no application window accepts WM_DELETE_WINDOW") {
		t.Fatalf("unrequested stop: %+v", r)
	}
	suite.App.Quit = &spec.Quit{File: "busy.quit", Timeout: dur("3s")}
	quit := &stoppingDriver{fakeDriver: newFake()}
	if r := run(suite, options, quit); r.Error != "" || r.Forced != "" || !quit.asked || quit.grace != 3*time.Second {
		t.Fatalf("quit file: %+v %+v", r, quit)
	}
	suite.App.Quit.File = "/elsewhere/busy.quit"
	if r := run(suite, options, &stoppingDriver{fakeDriver: newFake()}); !r.Execution {
		t.Fatalf("quit file outside the workdir accepted: %+v", r)
	}
	suite.App.Quit.File = "busy.quit"
	ignored := &stoppingDriver{fakeDriver: newFake()}
	ignored.launchHook = nil
	r := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return ignored, nil }, options)
	if !r.Execution || !strings.Contains(r.Error, "quit: the application did not exit within 3s after kago created") || r.Forced == "" {
		t.Fatalf("ignored quit file: %+v", r)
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
	if want, _ := os.ReadFile(approved); string(written) != string(want) {
		t.Fatal("written capture differs from the approved image of the same frame")
	}
}

// busyApp reports readiness in a file as rosier does: it writes busy when it
// reads an input, repaints red after work, and writes idle only after that
// repaint. Its quiet interval during the work is longer than the settling's.
type busyApp struct {
	*fakeDriver
	mu    sync.Mutex
	ready string
	work  time.Duration
	idle  bool
	// busyInputs counts inputs that arrived while the file said busy.
	busyInputs int
}

func (b *busyApp) Launch(ctx context.Context, a driver.App) error {
	b.ready = a.Env["READY"]
	return errors.Join(b.fakeDriver.Launch(ctx, a), os.WriteFile(b.ready, []byte("idle"), 0600))
}

func (b *busyApp) Input(_ context.Context, in driver.Input) error {
	if state, err := os.ReadFile(b.ready); err != nil || string(state) == "busy" {
		b.busyInputs++
	}
	if in.Text != "load" {
		return nil
	}
	if err := os.WriteFile(b.ready, []byte("busy"), 0600); err != nil {
		return err
	}
	time.AfterFunc(b.work, func() {
		b.mu.Lock()
		b.frame = painted(color.RGBA{R: 255, A: 255})
		b.mu.Unlock()
		b.changes <- struct{}{}
		if b.idle {
			_ = os.WriteFile(b.ready, []byte("idle"), 0600)
		}
	})
	return nil
}

func (b *busyApp) Capture(context.Context) (*image.RGBA, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.frame, nil
}

// readySpec runs keys and then a shot named after the scenario, with app.ready set.
func readySpec(t *testing.T, keys ...string) (*spec.Spec, Options) {
	t.Helper()
	suite, options := makeSpec(t)
	options.Update = true
	suite.App.Env = map[string]string{"READY": "${workdir}/ready"}
	suite.App.Ready = &spec.Ready{File: "ready", Equals: "idle", StableFor: dur("20ms"), Timeout: dur("1s")}
	steps := []spec.Step{}
	for _, key := range keys {
		steps = append(steps, spec.Step{Key: &key})
	}
	suite.Scenarios[0].Steps = append(steps, spec.Step{Shot: &spec.Shot{Name: "loaded"}})
	return suite, options
}

// TestShotWaitsForAppReady proves a shot is never captured while app.ready
// says busy: the application's work pauses the screen longer than the
// settling quiet interval, so without the ready wait the shot shows the frame
// from before the work. An input the application ignores leaves the file as
// it was, and the shot passes without requiring a change.
func TestShotWaitsForAppReady(t *testing.T) {
	for _, test := range []struct {
		name  string
		keys  []string
		idle  bool
		red   bool
		error string
	}{
		{"busy then idle", []string{"load"}, true, true, ""},
		{"ignored input", []string{"other"}, true, false, ""},
		{"no input", nil, true, false, ""},
		{"stays busy", []string{"load"}, false, false, "shot: app.ready.file"},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := readySpec(t, test.keys...)
			device := &busyApp{fakeDriver: newFake(), work: 150 * time.Millisecond, idle: test.idle}
			result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
			if test.error != "" {
				if !strings.Contains(result.Error, test.error) {
					t.Fatalf("error %q, want %q", result.Error, test.error)
				}
				return
			}
			if result.Error != "" {
				t.Fatal(result.Error)
			}
			frame, err := loadPNG(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", suite.Scenarios[0].Name, "loaded.png"))
			if err != nil {
				t.Fatal(err)
			}
			if red := frame.RGBAAt(1, 1).R == 255; red != test.red {
				t.Fatalf("captured red=%t, want %t: the shot was taken while app.ready said busy", red, test.red)
			}
			shot := result.Steps[len(result.Steps)-1]
			if shot.Reason != "app.ready" || shot.WaitDuration < 20*time.Millisecond {
				t.Fatalf("shot trace %q waited %s, want the app.ready hold", shot.Reason, shot.WaitDuration)
			}
		})
	}
}

// TestStepStableForReplacesQuietInterval proves an input step's stable_for
// replaces the settling quiet interval for that input only: the application
// repaints after a pause longer than the suite's interval.
func TestStepStableForReplacesQuietInterval(t *testing.T) {
	for _, test := range []struct {
		quiet string
		red   bool
	}{{"", false}, {"300ms", true}} {
		suite, options := makeSpec(t)
		options.Update = true
		key := "load"
		step := spec.Step{Key: &key}
		if test.quiet != "" {
			step.StableFor = dur(test.quiet)
		}
		suite.App.Env = map[string]string{"READY": "${workdir}/ready"}
		suite.Scenarios[0].Steps = []spec.Step{step, {Shot: &spec.Shot{Name: "loaded"}}}
		device := &busyApp{fakeDriver: newFake(), work: 100 * time.Millisecond}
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

// TestInputWaitsForAppReady proves an input is never sent while app.ready
// says busy, and that a file that has held for stable_for since its last
// write lets inputs go at once, so keys pressed in a row pay no hold each.
func TestInputWaitsForAppReady(t *testing.T) {
	for _, test := range []struct {
		name  string
		keys  []string
		hold  string
		idle  bool
		quick bool
		error string
	}{
		{"busy then idle", []string{"load", "other"}, "20ms", true, false, ""},
		{"held since the last write", []string{"other", "other", "other"}, "300ms", true, true, ""},
		{"stays busy", []string{"load", "other"}, "20ms", false, false, "input: app.ready.file"},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := readySpec(t, test.keys...)
			suite.App.Ready.StableFor = dur(test.hold)
			device := &busyApp{fakeDriver: newFake(), work: 150 * time.Millisecond, idle: test.idle}
			result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
			if device.busyInputs != 0 {
				t.Fatalf("%d inputs arrived while app.ready said busy", device.busyInputs)
			}
			if test.error != "" {
				if !strings.Contains(result.Error, test.error) {
					t.Fatalf("error %q, want %q", result.Error, test.error)
				}
				return
			}
			if result.Error != "" {
				t.Fatal(result.Error)
			}
			for _, step := range result.Steps[1:len(test.keys)] {
				if quick := step.Duration < 150*time.Millisecond; quick != test.quick {
					t.Fatalf("key step took %s, want quick=%t: only a busy file or a recent write holds an input", step.Duration, test.quick)
				}
			}
		})
	}
}

// dur parses a test duration literal.
func dur(text string) spec.Duration {
	d, err := spec.ParseDuration(text)
	if err != nil {
		panic(err)
	}
	return d
}
