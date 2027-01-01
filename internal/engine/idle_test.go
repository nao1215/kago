package engine

import (
	"context"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/spec"
)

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
	// inputs records when each input arrived.
	inputs []time.Time
	// writeErr records a failed idle write of the work timer.
	writeErr error
}

// idleWriteError returns the error of the idle write made after the work.
func (b *busyApp) idleWriteError() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.writeErr
}

func (b *busyApp) Launch(ctx context.Context, a driver.App) error {
	b.ready = a.Env["READY"]
	return errors.Join(b.fakeDriver.Launch(ctx, a), os.WriteFile(b.ready, []byte("idle"), 0600))
}

func (b *busyApp) Input(_ context.Context, in gui.Input) error {
	b.inputs = append(b.inputs, time.Now())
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
			if err := os.WriteFile(b.ready, []byte("idle"), 0600); err != nil {
				b.mu.Lock()
				b.writeErr = err
				b.mu.Unlock()
			}
		}
	})
	return nil
}

func (b *busyApp) Capture(context.Context) (*image.RGBA, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.frame, nil
}

// readySpec runs keys and then a shot named after the scenario, with app.idle set.
func readySpec(t *testing.T, keys ...string) (*spec.Spec, Options) {
	t.Helper()
	suite, options := makeSpec(t)
	options.Update = true
	suite.App.Env = map[string]string{"READY": "${workdir}/ready"}
	suite.App.Idle = &spec.Idle{File: "ready", Equals: new("idle"), StableFor: dur("20ms"), Timeout: dur("1s")}
	steps := []spec.Step{}
	for _, key := range keys {
		steps = append(steps, spec.Step{Key: &key})
	}
	suite.Scenarios[0].Steps = append(steps, spec.Step{Shot: &spec.Shot{Name: "loaded"}})
	return suite, options
}

// TestShotWaitsForAppIdle proves a shot is never captured while app.idle
// says busy: the application's work pauses the screen longer than the
// settling quiet interval, so without the ready wait the shot shows the frame
// from before the work. An input the application ignores leaves the file as
// it was, and the shot passes without requiring a change.
func TestShotWaitsForAppIdle(t *testing.T) {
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
		{"stays busy", []string{"load"}, false, false, "shot: app.idle.file"},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := readySpec(t, test.keys...)
			device := &busyApp{fakeDriver: newFake(), work: 150 * time.Millisecond, idle: test.idle}
			res := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
			if err := device.idleWriteError(); err != nil {
				t.Fatal(err)
			}
			if test.error != "" {
				if !strings.Contains(res.Error, test.error) {
					t.Fatalf("error %q, want %q", res.Error, test.error)
				}
				return
			}
			if res.Error != "" {
				t.Fatal(res.Error)
			}
			frame, err := loadPNG(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", suite.Scenarios[0].Name, "loaded.png"))
			if err != nil {
				t.Fatal(err)
			}
			if red := frame.RGBAAt(1, 1).R == 255; red != test.red {
				t.Fatalf("captured red=%t, want %t: the shot was taken while app.idle said busy", red, test.red)
			}
			shot := res.Steps[len(res.Steps)-1]
			if shot.Reason != "app.idle" || shot.WaitDuration < 20*time.Millisecond {
				t.Fatalf("shot trace %q waited %s, want the app.idle hold", shot.Reason, shot.WaitDuration)
			}
		})
	}
}

// TestInputWaitsForAppIdle proves an input is never sent while app.idle
// says busy, and that a file that has held for stable_for since its last
// write lets inputs go at once, so keys pressed in a row pay no hold each.
// Each bound is a duration the engine must wait: a key after load waits at
// least the work, and a key that waited for the hold would take at least the
// hold, which is long enough that no machine needs it for a quick key.
func TestInputWaitsForAppIdle(t *testing.T) {
	work := 150 * time.Millisecond
	for _, test := range []struct {
		name  string
		keys  []string
		hold  time.Duration
		idle  bool
		quick bool
		error string
	}{
		{"busy then idle", []string{"load", "other"}, 20 * time.Millisecond, true, false, ""},
		{"held since the last write", []string{"other", "other", "other"}, 2 * time.Second, true, true, ""},
		{"stays busy", []string{"load", "other"}, 20 * time.Millisecond, false, false, "input: app.idle.file"},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := readySpec(t, test.keys...)
			suite.App.Idle.StableFor = dur(test.hold.String())
			suite.App.Idle.Timeout = dur("10s")
			if test.error != "" {
				suite.App.Idle.Timeout = dur("1s")
			}
			device := &busyApp{fakeDriver: newFake(), work: work, idle: test.idle}
			res := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
			if err := device.idleWriteError(); err != nil {
				t.Fatal(err)
			}
			if device.busyInputs != 0 {
				t.Fatalf("%d inputs arrived while app.idle said busy", device.busyInputs)
			}
			if test.error != "" {
				if !strings.Contains(res.Error, test.error) {
					t.Fatalf("error %q, want %q", res.Error, test.error)
				}
				return
			}
			if res.Error != "" {
				t.Fatal(res.Error)
			}
			// A step's clock starts after the step before it finished, so the
			// wait shows between the inputs the application received.
			for i := 1; i < len(device.inputs); i++ {
				gap := device.inputs[i].Sub(device.inputs[i-1])
				if test.quick && gap >= test.hold {
					t.Fatalf("input %d came %s after the one before, at least the %s hold: an input waited although the file had held since its last write", i+1, gap, test.hold)
				}
				if !test.quick && gap < work {
					t.Fatalf("input %d came %s after the one before, less than the %s the application was busy", i+1, gap, work)
				}
			}
		})
	}
}

func TestIdleTransitions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	res := make(chan error, 1)
	go func() {
		_, err := waitFile(ctx, testWorkdir(t, path), spec.Idle{File: path, Equals: new("idle"), StableFor: dur("30ms"), Timeout: dur("500ms")}.Probe())
		res <- err
	}()
	if err := os.WriteFile(path, []byte("busy"), 0600); err != nil {
		t.Fatal(err)
	}
	type writeResult struct {
		at  time.Time
		err error
	}
	written := make(chan writeResult, 1)
	scheduled := time.Now()
	timer := time.AfterFunc(40*time.Millisecond, func() {
		err := os.WriteFile(path, []byte("idle\n"), 0600)
		written <- writeResult{time.Now(), err}
		if err != nil {
			cancel()
		}
	})
	defer timer.Stop()
	err := <-res
	returned := time.Now()
	write := <-written
	if err != nil || write.err != nil {
		t.Fatalf("idle write finished at %s: %v, wait returned at %s: %v", write.at.Sub(start), write.err, returned.Sub(start), err)
	}
	if returned.Sub(scheduled) < 60*time.Millisecond {
		t.Fatalf("ready hold duration not honored: idle write finished at %s, wait returned at %s", write.at.Sub(start), returned.Sub(start))
	}
	if _, err := waitFile(ctx, testWorkdir(t, path), spec.Idle{File: path, Equals: new("busy"), Timeout: dur("40ms"), StableFor: dur("10ms")}.Probe()); err == nil {
		t.Fatal("wrong file content accepted")
	}
}

func TestIdleCreatesParentAndRenamesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "signal")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	writes := make(chan error, 1)
	timer := time.AfterFunc(30*time.Millisecond, func() {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			writes <- err
			return
		}
		if err := os.WriteFile(path+".tmp", []byte("idle"), 0600); err != nil {
			writes <- err
			return
		}
		writes <- os.Rename(path+".tmp", path)
	})
	defer timer.Stop()
	if _, err := waitFile(ctx, testWorkdir(t, path), spec.Idle{File: path, Equals: new("idle"), StableFor: dur("20ms"), Timeout: dur("500ms")}.Probe()); err != nil {
		t.Fatal(err)
	}
	if err := <-writes; err != nil {
		t.Fatal(err)
	}
}

func TestIdleTimeoutReportsObservedValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready")
	if err := os.WriteFile(path, []byte("busy: thumbnails"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := waitFile(context.Background(), testWorkdir(t, path), spec.Idle{File: path, Equals: new("idle"), StableFor: dur("1ms"), Timeout: dur("10ms")}.Probe())
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "busy: thumbnails") {
		t.Fatalf("missing timeout evidence: %v", err)
	}
}

func TestIdleEndpointUsesSuccessfulHoldStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signal")
	if err := os.WriteFile(path, []byte("busy"), 0600); err != nil {
		t.Fatal(err)
	}
	// One goroutine writes the values in order. Separate timers could fire out
	// of order on a loaded machine and leave "busy" as the final value.
	// The last write is bracketed by the times taken before and after it:
	// under -race on CI the writer was descheduled for 66 ms after its write,
	// so a time taken after the write alone is no lower bound.
	written := make(chan [2]time.Time, 1)
	failures := make(chan error, 1)
	go func() {
		var started time.Time
		for _, value := range []string{"idle", "busy", "idle"} {
			<-time.After(30 * time.Millisecond)
			started = time.Now()
			if err := os.WriteFile(path, []byte(value), 0600); err != nil {
				failures <- err
				return
			}
		}
		written <- [2]time.Time{started, time.Now()}
		failures <- nil
	}()
	hold := 200 * time.Millisecond
	endpoint, err := waitFile(context.Background(), testWorkdir(t, path), spec.Idle{File: path, Equals: new("idle"), StableFor: dur("200ms"), Timeout: dur("1s")}.Probe())
	returned := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	lastWrite := <-written
	// The successful hold starts at the last write, and the wait returns a
	// full hold after it began. An endpoint taken at an earlier write, or
	// when the hold was confirmed, fails one of the two comparisons; neither
	// depends on how fast the machine runs.
	if endpoint.Before(lastWrite[0]) {
		t.Fatal("endpoint precedes the last write", lastWrite[0].Sub(endpoint))
	}
	if returned.Sub(endpoint) < hold {
		t.Fatal("endpoint is not the successful hold's first observation", returned.Sub(endpoint))
	}
	if err := <-failures; err != nil {
		t.Fatal(err)
	}
}

func TestIdleWithoutEqualsAcceptsAnyContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "address")
	if err := os.WriteFile(path, []byte("127.0.0.1:8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := waitFile(context.Background(), testWorkdir(t, path), spec.Idle{File: path, Timeout: dur("1s")}.Probe()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := waitFile(context.Background(), testWorkdir(t, path), spec.Idle{File: path, Timeout: dur("30ms")}.Probe()); err == nil {
		t.Fatal("empty ready file accepted")
	}
}

// TestFileWaitAfterInputRequiresChange pins the measured file wait: a file
// that already holds is accepted only after a write or a non-holding read
// that follows the watch start, while a standalone wait accepts it at once.
// The value from before the input never ends the wait early: it waits for the
// first write until the timeout, then for the hold.
func TestFileWaitAfterInputRequiresChange(t *testing.T) {
	for _, test := range []struct {
		name   string
		hold   string
		writes []string
		gap    time.Duration
		accept bool
	}{
		{"untouched", "40ms", nil, 0, false},
		{"rewritten with the same value", "40ms", []string{"idle"}, 0, true},
		{"busy then idle", "40ms", []string{"busy", "idle"}, 0, true},
		{"busy and idle after the hold", "40ms", []string{"busy", "idle"}, 150 * time.Millisecond, true},
		{"busy and idle without a hold", "", []string{"busy", "idle"}, 150 * time.Millisecond, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "busy")
			if err := os.WriteFile(path, []byte("idle"), 0600); err != nil {
				t.Fatal(err)
			}
			probe := spec.Wait{File: path, Equals: new("idle"), Timeout: dur("700ms")}
			if test.hold != "" {
				probe.StableFor = dur(test.hold)
			}
			w, err := openFileWait(t.Context(), testWorkdir(t, path), probe.Probe(), true)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := w.close(); err != nil {
					t.Error(err)
				}
			})
			start := time.Now()
			// Each write follows the one before by gap, in order.
			writes := make(chan error, len(test.writes))
			var next func(int)
			next = func(i int) {
				if i == len(test.writes) {
					return
				}
				time.AfterFunc(test.gap, func() {
					writes <- os.WriteFile(path, []byte(test.writes[i]), 0600)
					next(i + 1)
				})
			}
			next(0)
			endpoint, err := w.wait(context.Background())
			for range test.writes {
				if werr := <-writes; werr != nil {
					t.Fatal(werr)
				}
			}
			if (err == nil) != test.accept {
				t.Fatal(err)
			}
			if err != nil && !strings.Contains(err.Error(), "wait.file "+path+": the file did not change after the input") {
				t.Fatal(err)
			}
			if err == nil && endpoint.Before(start.Add(time.Duration(len(test.writes))*test.gap)) {
				t.Fatal("endpoint precedes the last write", endpoint.Sub(start))
			}
		})
	}
	path := filepath.Join(t.TempDir(), "busy")
	if err := os.WriteFile(path, []byte("idle"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := waitFile(context.Background(), testWorkdir(t, path), spec.Wait{File: path, Equals: new("idle"), StableFor: dur("1ms"), Timeout: dur("400ms")}.Probe()); err != nil {
		t.Fatal("standalone wait rejected a holding file", err)
	}
}

// TestProbeHeld accepts a file only when it holds and its last write is at
// least stable_for old.
func TestProbeHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready")
	p := spec.Probe{Scope: "app.idle", Path: path, Equals: new("idle"), Hold: time.Hour}
	check := func(want bool) {
		t.Helper()
		if held, err := alreadyHeld(testWorkdir(t, path), p); err != nil || held != want {
			t.Fatalf("held = %t, %v; want %t", held, err, want)
		}
	}
	check(false)
	if err := os.WriteFile(path, []byte("idle\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check(false)
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := os.WriteFile(path, []byte("busy: decode"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	check(false)
}

// fencedBusyApp is busyApp whose application reads its input only when the
// driver's fence waits for it, as a busy toolkit reads its queue late.
type fencedBusyApp struct {
	*busyApp
	queued []gui.Input
	fences int
}

func (f *fencedBusyApp) Input(_ context.Context, in gui.Input) error {
	f.queued = append(f.queued, in)
	return nil
}

func (f *fencedBusyApp) AwaitInputRead(ctx context.Context) error {
	f.fences++
	for _, in := range f.queued {
		if err := f.busyApp.Input(ctx, in); err != nil {
			return err
		}
	}
	f.queued = nil
	return nil
}

func (f *fencedBusyApp) ActiveClient() uint64 { return 1 }

// TestUnsettledInputIsFencedBeforeReadiness proves after_input: false turns
// off settling but not the input fence: before app.idle is read for a shot
// or an input, the application has read the input sent before, so the idle
// it wrote before that input cannot pass for its answer to it.
func TestUnsettledInputIsFencedBeforeReadiness(t *testing.T) {
	for _, test := range []struct {
		name string
		keys []string
	}{
		{"shot after the input", []string{"load"}},
		{"input after the input", []string{"load", "other"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := readySpec(t, test.keys...)
			off := false
			suite.Scenarios[0].Steps[0].AfterInput = &off
			device := &fencedBusyApp{busyApp: &busyApp{fakeDriver: newFake(), work: 150 * time.Millisecond, idle: true}}
			res := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
			if err := device.idleWriteError(); err != nil {
				t.Fatal(err)
			}
			if res.Error != "" {
				t.Fatal(res.Error)
			}
			if device.busyInputs != 0 {
				t.Fatalf("%d inputs were read while app.idle said busy", device.busyInputs)
			}
			frame, err := loadPNG(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", suite.Scenarios[0].Name, "loaded.png"))
			if err != nil {
				t.Fatal(err)
			}
			if frame.RGBAAt(1, 1).R != 255 {
				t.Fatalf("the shot accepted the idle written before the input (fenced %d times)", device.fences)
			}
		})
	}
}

// mkfifo creates a FIFO that no process writes to.
func mkfifo(t *testing.T, path string) {
	t.Helper()
	if out, err := process.Run(context.Background(), "", os.Environ(), "mkfifo", path); err != nil {
		t.Fatalf("mkfifo: %v: %s", err, out)
	}
}

// within fails the test when call does not return within five seconds, and
// returns its error otherwise.
func within(t *testing.T, call func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("blocked past five seconds")
		return nil
	}
}

// TestProbeHoldsOnlyARegularFile proves app.idle and a file wait hold only
// on a regular file, as atago's services[].ready.file does: a directory, a
// symbolic link to a file that would hold, or a FIFO with no writer at the
// path keeps the wait going without blocking, the timeout names the kind,
// and a regular file written there in its place ends the wait.
func TestProbeHoldsOnlyARegularFile(t *testing.T) {
	for _, test := range []struct {
		kind  string
		place func(t *testing.T, path string)
	}{
		{"directory", func(t *testing.T, path string) {
			if err := os.MkdirAll(filepath.Join(path, "inside"), 0700); err != nil {
				t.Fatal(err)
			}
		}},
		{"symbolic link", func(t *testing.T, path string) {
			target := filepath.Join(filepath.Dir(path), "target")
			if err := os.WriteFile(target, []byte("idle"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("target", path); err != nil {
				t.Fatal(err)
			}
		}},
		{"named pipe", func(t *testing.T, path string) { mkfifo(t, path) }},
	} {
		t.Run(test.kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ready")
			test.place(t, path)
			work := testWorkdir(t, path)
			p := spec.Idle{File: path, Timeout: dur("100ms")}.Probe()
			if err := within(t, func() error {
				held, err := alreadyHeld(work, p)
				if held {
					return errors.New("held")
				}
				return err
			}); err != nil {
				t.Fatalf("already held: %v", err)
			}
			wait := func() error { _, err := waitFile(context.Background(), work, p); return err }
			if err := within(t, wait); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), test.kind+", not a regular file") {
				t.Fatalf("wait on a %s: %v", test.kind, err)
			}
			p.Timeout = 2 * time.Second
			replaced := make(chan error, 1)
			timer := time.AfterFunc(50*time.Millisecond, func() {
				replaced <- errors.Join(os.RemoveAll(path), os.WriteFile(path, []byte("idle"), 0600))
			})
			defer timer.Stop()
			if err := within(t, wait); err != nil {
				t.Fatalf("wait after the %s was replaced: %v", test.kind, err)
			}
			if err := <-replaced; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// testWorkdir opens the nearest existing directory above path as the
// scenario workdir the probe reads through, and closes it after the test.
func testWorkdir(t *testing.T, path string) *workdir {
	t.Helper()
	dir := filepath.Dir(path)
	for {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		dir = filepath.Dir(dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	return &workdir{dir: dir, root: root}
}

// TestEmptyEqualsWaitsForAnEmptyFile proves an explicit equals: "" holds
// when the file is empty, as an application that truncates its status file
// when it finishes leaves it, and not while the file holds other text.
func TestEmptyEqualsWaitsForAnEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status")
	suite, err := spec.Parse("empty.kago.yaml", []byte("version: '1'\napp: {command: app, size: [8, 8], idle: {file: status, equals: '', timeout: 50ms}}\nscenarios: [{name: s, steps: [{wait: {file: status, equals: '', timeout: 50ms}}, {shot: initial}]}]\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, probe := range map[string]spec.Probe{"app.idle": suite.App.Idle.Probe(), "wait": suite.Scenarios[0].Steps[0].Wait.Probe()} {
		probe.Path = path
		if err := os.WriteFile(path, []byte("busy"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := waitFile(context.Background(), testWorkdir(t, path), probe); err == nil {
			t.Fatalf("%s: equals '' accepted a busy file", name)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := waitFile(context.Background(), testWorkdir(t, path), probe); err != nil {
			t.Fatalf("%s: equals '' rejected the empty file: %v", name, err)
		}
	}
}

// TestObserveAddsNoWatchForItsOwnFile proves that a write to the probe file
// does not add its directory to the watcher again.
// On Windows the add waits, without a deadline, for the goroutine that hands
// out the events, and that goroutine waits for the event loop calling it.
func TestObserveAddsNoWatchForItsOwnFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "busy")
	if err := os.WriteFile(path, []byte("idle"), 0o600); err != nil {
		t.Fatal(err)
	}
	idle := "idle"
	w, err := openFileWait(t.Context(), testWorkdir(t, dir), spec.Probe{Scope: "app.idle", Path: path, Equals: &idle, Hold: time.Second, Timeout: time.Second}, false)
	if err != nil {
		t.Fatal(err)
	}
	// Adding to a closed watcher fails, so an add shows as an error.
	if err := w.close(); err != nil {
		t.Fatal(err)
	}
	if err := w.observe(context.Background(), fsnotify.Event{Name: path, Op: fsnotify.Write}); err != nil {
		t.Errorf("a write to the probe file: %v", err)
	}
	if err := w.observe(context.Background(), fsnotify.Event{Name: dir, Op: fsnotify.Remove}); !errors.Is(err, fsnotify.ErrClosed) {
		t.Errorf("a replaced parent is watched: got %v, want %v", err, fsnotify.ErrClosed)
	}
}

// TestRewatchAddsADirectoryOnce proves that a parent created and removed
// again before its event arrives does not add the directory above it a second
// time, and that a watched directory replaced by another is added again.
func TestRewatchAddsADirectoryOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "state", "busy")
	w, err := openFileWait(t.Context(), testWorkdir(t, dir), spec.Probe{Scope: "app.idle", Path: path, Hold: time.Second, Timeout: time.Second}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !w.watched[dir] {
		t.Fatalf("watched %v, want %q", w.watched, dir)
	}
	// Adding to a closed watcher fails, so an add shows as an error. A
	// missing directory fails the same way, so it is there for the second.
	if err := w.close(); err != nil {
		t.Fatal(err)
	}
	w.state.probe.Path = filepath.Join(dir, "busy")
	if err := w.watch(t.Context()); err != nil {
		t.Errorf("a watched directory was added again: %v", err)
	}
	if err := w.observe(context.Background(), fsnotify.Event{Name: dir, Op: fsnotify.Create}); err != nil {
		t.Errorf("the event of a directory already added again: %v", err)
	}
	if err := w.observe(context.Background(), fsnotify.Event{Name: dir, Op: fsnotify.Remove}); !errors.Is(err, fsnotify.ErrClosed) {
		t.Errorf("a replaced directory is watched again: got %v, want %v", err, fsnotify.ErrClosed)
	}
}

// TestFileWaitKeepsItsTimeoutUnderWrites proves that the wait keeps its
// timeout while the application writes the probe file and
// others beside it as fast as it can. On Windows it once never returned.
func TestFileWaitKeepsItsTimeoutUnderWrites(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "busy")
	if err := os.WriteFile(path, []byte("busy"), 0o600); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var writers sync.WaitGroup
	for i := range 4 {
		writers.Go(func() {
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				name := path
				if i > 0 {
					name = filepath.Join(dir, "other"+strconv.Itoa(i)+"-"+strconv.Itoa(n%50))
				}
				// A write that meets another open of the file fails on
				// Windows; the next one follows at once.
				_ = os.WriteFile(name, []byte("busy"), 0o600) //nolint:errcheck // see above
			}
		})
	}
	defer writers.Wait()
	defer close(stop)
	idle := "idle"
	work := testWorkdir(t, dir)
	for range 5 {
		done := make(chan error, 1)
		go func() {
			_, err := waitFile(context.Background(), work, spec.Probe{Scope: "app.idle", Path: path, Equals: &idle, Hold: 50 * time.Millisecond, Timeout: 300 * time.Millisecond})
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("the wait accepted a file that never held")
			}
			t.Log(err)
		case <-time.After(20 * time.Second):
			t.Fatal("the wait outlived its 300ms timeout by 20s")
		}
	}
}
