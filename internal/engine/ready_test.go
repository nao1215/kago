package engine

import (
	"context"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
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

// readySpec runs keys and then a shot named after the scenario, with app.ready set.
func readySpec(t *testing.T, keys ...string) (*spec.Spec, Options) {
	t.Helper()
	suite, options := makeSpec(t)
	options.Update = true
	suite.App.Env = map[string]string{"READY": "${workdir}/ready"}
	suite.App.Ready = &spec.Ready{File: "ready", Equals: new("idle"), StableFor: dur("20ms"), Timeout: dur("1s")}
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
			if err := device.idleWriteError(); err != nil {
				t.Fatal(err)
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

// TestInputWaitsForAppReady proves an input is never sent while app.ready
// says busy, and that a file that has held for stable_for since its last
// write lets inputs go at once, so keys pressed in a row pay no hold each.
// Each bound is a duration the engine must wait: a key after load waits at
// least the work, and a key that waited for the hold would take at least the
// hold, which is long enough that no machine needs it for a quick key.
func TestInputWaitsForAppReady(t *testing.T) {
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
		{"stays busy", []string{"load", "other"}, 20 * time.Millisecond, false, false, "input: app.ready.file"},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := readySpec(t, test.keys...)
			suite.App.Ready.StableFor = dur(test.hold.String())
			suite.App.Ready.Timeout = dur("10s")
			if test.error != "" {
				suite.App.Ready.Timeout = dur("1s")
			}
			device := &busyApp{fakeDriver: newFake(), work: work, idle: test.idle}
			result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
			if err := device.idleWriteError(); err != nil {
				t.Fatal(err)
			}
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
				if test.quick && step.Duration >= test.hold {
					t.Fatalf("key step took %s, at least the %s hold: an input waited although the file had held since its last write", step.Duration, test.hold)
				}
				if !test.quick && step.Duration < work {
					t.Fatalf("key step took %s, less than the %s the application was busy", step.Duration, work)
				}
			}
		})
	}
}

func TestReadyTransitions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := waitFile(ctx, testWorkdir(t, path), spec.Ready{File: path, Equals: new("idle"), StableFor: dur("30ms"), Timeout: dur("500ms")}.Probe())
		result <- err
	}()
	if err := os.WriteFile(path, []byte("busy"), 0600); err != nil {
		t.Fatal(err)
	}
	timer := time.AfterFunc(40*time.Millisecond, func() {
		resultErr := os.WriteFile(path, []byte("idle\n"), 0600)
		if resultErr != nil {
			cancel()
		}
	})
	defer timer.Stop()
	start := time.Now()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 60*time.Millisecond {
		t.Fatal("ready hold duration not honored")
	}
	if _, err := waitFile(ctx, testWorkdir(t, path), spec.Ready{File: path, Equals: new("busy"), Timeout: dur("40ms"), StableFor: dur("10ms")}.Probe()); err == nil {
		t.Fatal("wrong file content accepted")
	}
}

func TestReadyCreatesParentAndRenamesFile(t *testing.T) {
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
	if _, err := waitFile(ctx, testWorkdir(t, path), spec.Ready{File: path, Equals: new("idle"), StableFor: dur("20ms"), Timeout: dur("500ms")}.Probe()); err != nil {
		t.Fatal(err)
	}
	if err := <-writes; err != nil {
		t.Fatal(err)
	}
}

func TestReadyTimeoutReportsObservedValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready")
	if err := os.WriteFile(path, []byte("busy: thumbnails"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := waitFile(context.Background(), testWorkdir(t, path), spec.Ready{File: path, Equals: new("idle"), StableFor: dur("1ms"), Timeout: dur("10ms")}.Probe())
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "busy: thumbnails") {
		t.Fatalf("missing timeout evidence: %v", err)
	}
}

func TestReadyEndpointUsesSuccessfulHoldStart(t *testing.T) {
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
	endpoint, err := waitFile(context.Background(), testWorkdir(t, path), spec.Ready{File: path, Equals: new("idle"), StableFor: dur("200ms"), Timeout: dur("1s")}.Probe())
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

func TestReadyWithoutEqualsAcceptsAnyContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "address")
	if err := os.WriteFile(path, []byte("127.0.0.1:8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := waitFile(context.Background(), testWorkdir(t, path), spec.Ready{File: path, Timeout: dur("1s")}.Probe()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := waitFile(context.Background(), testWorkdir(t, path), spec.Ready{File: path, Timeout: dur("30ms")}.Probe()); err == nil {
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
			w, err := newFileWait(testWorkdir(t, path), probe.Probe(), true)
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
	p := spec.Probe{Scope: "app.ready", Path: path, Equals: new("idle"), Hold: time.Hour}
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
	queued []driver.Input
	fences int
}

func (f *fencedBusyApp) Input(_ context.Context, in driver.Input) error {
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
// off settling but not the input fence: before app.ready is read for a shot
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
			result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
			if err := device.idleWriteError(); err != nil {
				t.Fatal(err)
			}
			if result.Error != "" {
				t.Fatal(result.Error)
			}
			if device.busyInputs != 0 {
				t.Fatalf("%d inputs were read while app.ready said busy", device.busyInputs)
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

// TestProbeRejectsFIFO proves a probe file that is a FIFO with no writer is
// rejected at once: opening it to read would block past every timeout.
func TestProbeRejectsFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready")
	mkfifo(t, path)
	p := spec.Ready{File: path, Timeout: dur("1s")}.Probe()
	for name, call := range map[string]func() error{
		"wait":         func() error { _, err := waitFile(context.Background(), testWorkdir(t, path), p); return err },
		"already held": func() error { _, err := alreadyHeld(testWorkdir(t, path), p); return err },
	} {
		if err := within(t, call); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("%s: %v", name, err)
		}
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

// TestReadyFollowsALinkInsideTheWorkdir proves a probe file that is a
// relative symbolic link to a file in a subdirectory of the workdir sees a
// write to the target, which changes nothing in the link's own directory,
// and sees the link retargeted to another file.
func TestReadyFollowsALinkInsideTheWorkdir(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(dir string) error
	}{
		{"target written", func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "state", "ready"), []byte("idle"), 0600)
		}},
		{"link retargeted", func(dir string) error {
			if err := os.WriteFile(filepath.Join(dir, "other", "ready"), []byte("idle"), 0600); err != nil {
				return err
			}
			if err := os.Symlink(filepath.Join("other", "ready"), filepath.Join(dir, "ready.new")); err != nil {
				return err
			}
			return os.Rename(filepath.Join(dir, "ready.new"), filepath.Join(dir, "ready"))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, sub := range []string{"state", "other"} {
				if err := os.MkdirAll(filepath.Join(dir, sub), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "state", "ready"), []byte("busy"), 0600); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "ready")
			if err := os.Symlink(filepath.Join("state", "ready"), path); err != nil {
				t.Fatal(err)
			}
			work := testWorkdir(t, path)
			w, err := newFileWait(work, spec.Ready{File: path, Equals: new("idle"), StableFor: dur("10ms"), Timeout: dur("2s")}.Probe(), false)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := w.close(); err != nil {
					t.Error(err)
				}
			})
			changed := make(chan error, 1)
			timer := time.AfterFunc(50*time.Millisecond, func() { changed <- test.change(dir) })
			defer timer.Stop()
			if _, err := w.wait(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := <-changed; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestEmptyEqualsWaitsForAnEmptyFile proves an explicit equals: "" holds
// when the file is empty, as an application that truncates its status file
// when it finishes leaves it, and not while the file holds other text.
func TestEmptyEqualsWaitsForAnEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status")
	suite, err := spec.Parse("empty.kago.yaml", []byte("version: '1'\napp: {command: app, size: [8, 8], ready: {file: status, equals: '', timeout: 50ms}}\nscenarios: [{name: s, steps: [{wait: {file: status, equals: '', timeout: 50ms}}, {shot: initial}]}]\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, probe := range map[string]spec.Probe{"app.ready": suite.App.Ready.Probe(), "wait": suite.Scenarios[0].Steps[0].Wait.Probe()} {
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
