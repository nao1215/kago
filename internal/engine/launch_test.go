package engine

import (
	"context"
	"errors"
	"image"
	"image/color"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/frame/frametest"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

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

// TestPrivateHome gives every scenario its own HOME and XDG base
// directories under the workdir, created before the fixtures are written, and
// lets app.env replace each of them.
func TestPrivateHome(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	suite.App.Fixtures = []spec.Fixture{{Path: "home/.config/app/settings.ini", Content: "seeded"}}
	want := map[string]string{"HOME": "home", "XDG_CONFIG_HOME": "home/.config", "XDG_DATA_HOME": "home/.local/share", "XDG_CACHE_HOME": "home/.cache", "XDG_STATE_HOME": "home/.local/state"}
	f := newFake()
	f.launchHook = func(a driver.App) {
		for key, rel := range want {
			if a.Env[key] != filepath.Join(a.Dir, rel) {
				t.Errorf("%s=%q, want %q", key, a.Env[key], filepath.Join(a.Dir, rel))
			}
			if info, err := os.Stat(a.Env[key]); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
				t.Errorf("%s: %v %v", key, info, err)
			}
		}
	}
	if r := runFake(t, suite, options, f); r.Error != "" {
		t.Fatal(r)
	}
	suite.App.Env = map[string]string{"HOME": "/elsewhere", "XDG_CACHE_HOME": "${workdir}/cache"}
	f = newFake()
	if r := runFake(t, suite, options, f); r.Error != "" {
		t.Fatal(r)
	}
	if f.launched.Env["HOME"] != "/elsewhere" || f.launched.Env["XDG_CACHE_HOME"] != filepath.Join(f.launched.Dir, "cache") || f.launched.Env["XDG_CONFIG_HOME"] != filepath.Join(f.launched.Dir, "home/.config") {
		t.Fatalf("app.env must win over the private defaults: %v", f.launched.Env)
	}
}

func TestStartupFailureRetainsLastFrame(t *testing.T) {
	suite, options := makeSpec(t)
	suite.Settling = spec.Settling{StableFor: dur("1s"), Timeout: dur("5ms")}
	res := runFake(t, suite, options, newFake())
	if !strings.Contains(res.Error, "unstable-actual.png") {
		t.Fatal(res.Error)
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
	frame := frametest.Solid(8, 8, color.RGBA{A: 255})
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
	res := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return p, nil }, options)
	if res.Error != "" {
		t.Fatal(res.Error)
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
	res := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return f, nil }, options)
	if !strings.Contains(res.Error, "display connection lost") {
		t.Fatal(res.Error)
	}
}

// TestLaunchResolvesCommandAndCwd proves the command is tokenized after
// expansion and cwd resolves in the scenario workdir, as atago's run does.
func TestLaunchResolvesCommandAndCwd(t *testing.T) {
	for cwd, want := range map[string]string{"": "", "sub": "sub", "${workdir}/sub": "sub", "/abs": "/abs"} {
		suite, options := makeSpec(t)
		suite.App.Command = new(`app --title "a b" --dir=${workdir} ${scenario}`)
		suite.App.Cwd = new(cwd)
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
	suite.App.Command, suite.App.Shell = new("app | tee ${workdir}/log"), new(true)
	f := newFake()
	runFake(t, suite, options, f)
	shell, err := spec.CommandLine("", true)
	if err != nil {
		t.Fatal(err)
	}
	if f.launched.Command != shell.Name || f.launched.Args[0] != "-c" || !strings.HasPrefix(f.launched.Args[1], "app | tee /") {
		t.Fatalf("shell launch %s %q", f.launched.Command, f.launched.Args)
	}
	suite.App.Command = new("app ${env:KAGO_TEST_UNSET_X}")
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
		// A missing quit file means the application ignored the request.
		_, err := os.Stat(d.quit)
		if errors.Is(err, fs.ErrNotExist) {
			return driver.Exit{Signal: "SIGTERM"}, nil
		}
		if err != nil {
			return driver.Exit{}, err
		}
	}
	return d.exit, nil
}

func TestStop(t *testing.T) {
	run := func(suite *spec.Spec, options Options, d *stoppingDriver) result.Result {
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
	failing := &stoppingDriver{fakeDriver: newFake(), exit: driver.Exit{Code: 1}}
	if r := run(suite, options, failing); r.Execution || !strings.Contains(r.Error, "quit: the application exited with status 1 after kago created the quit file ") || r.Forced != "" {
		t.Fatalf("failing exit after the quit file: %+v", r)
	}
	suite.App.Quit = nil
	crashed := &stoppingDriver{fakeDriver: newFake(), exit: driver.Exit{Crash: "SIGSEGV", Request: "WM_DELETE_WINDOW", Grace: time.Second}}
	if r := run(suite, options, crashed); r.Execution || r.Error != "the application was killed by SIGSEGV after WM_DELETE_WINDOW" || r.Forced != "" {
		t.Fatalf("crash after the close request: %+v", r)
	}
	// The launched process crashed and a descendant it left had to be signaled.
	crashedWithChild := &stoppingDriver{fakeDriver: newFake(), exit: driver.Exit{Signal: "SIGTERM", Crash: "SIGSEGV", Request: "WM_DELETE_WINDOW", Grace: time.Second}}
	if r := run(suite, options, crashedWithChild); r.Execution || r.Error != "the application was killed by SIGSEGV after WM_DELETE_WINDOW" || !strings.Contains(r.Forced, "kago sent SIGTERM") {
		t.Fatalf("crash hidden by descendant cleanup: %+v", r)
	}
	failedWithChild := &stoppingDriver{fakeDriver: newFake(), exit: driver.Exit{Signal: "SIGTERM", Code: 3, Unrequested: true, Request: "WM_DELETE_WINDOW"}}
	if r := run(suite, options, failedWithChild); r.Execution || r.Error != "the application exited with status 3 after WM_DELETE_WINDOW" {
		t.Fatalf("nonzero exit hidden by descendant cleanup: %+v", r)
	}
	suite.App.Quit = &spec.Quit{File: "busy.quit", Timeout: dur("3s")}
	ignored := &stoppingDriver{fakeDriver: newFake()}
	ignored.launchHook = nil
	r := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return ignored, nil }, options)
	if !r.Execution || !strings.Contains(r.Error, "quit: the application did not exit within 3s after kago created") || r.Forced == "" {
		t.Fatalf("ignored quit file: %+v", r)
	}
}

// TestStopUnsupported proves a driver that cannot wait for the application to
// exit fails a scenario with app.quit instead of skipping the quit file, and
// leaves a scenario without it to Close.
func TestStopUnsupported(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	if r := runFake(t, suite, options, newFake()); r.Error != "" || r.Forced != "" {
		t.Fatalf("stop without app.quit: %+v", r)
	}
	suite.App.Quit = &spec.Quit{File: "busy.quit", Timeout: dur("3s")}
	r := runFake(t, suite, options, newFake())
	if !r.Execution || !strings.Contains(r.Error, "app.quit: the driver cannot wait for the application to exit") {
		t.Fatalf("app.quit without a driver stop accepted: %+v", r)
	}
}

// TestFixtureFromFIFO proves a fixture copied from a FIFO with no writer
// fails the scenario instead of blocking it.
func TestFixtureFromFIFO(t *testing.T) {
	suite, options := makeSpec(t)
	mkfifo(t, filepath.Join(filepath.Dir(suite.Path), "pipe"))
	suite.App.Fixtures = []spec.Fixture{{Path: "copy", From: "pipe"}}
	factory := func(context.Context, int, int) (driver.Driver, error) { return newFake(), nil }
	var r result.Result
	if err := within(t, func() error { r = Run(context.Background(), suite, suite.Scenarios[0], factory, options); return nil }); err != nil {
		t.Fatal(err)
	}
	if !r.Execution || !strings.Contains(r.Error, "not a regular file") {
		t.Fatalf("FIFO fixture accepted: %+v", r)
	}
}

// TestWorkdirSymlinkEscape lets the application replace a workdir directory
// with a symbolic link to a directory outside the workdir: the quit file, the
// app.idle file and a file wait must not reach through it, and the scenario
// fails with an error that names the escape.
func TestWorkdirSymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "ready"), []byte("idle"), 0600); err != nil {
		t.Fatal(err)
	}
	link := func(d *stoppingDriver) {
		d.launchHook = func(a driver.App) {
			if err := os.Symlink(outside, filepath.Join(a.Dir, "out")); err != nil {
				t.Error(err)
			}
		}
	}
	run := func(suite *spec.Spec, options Options) result.Result {
		d := &stoppingDriver{fakeDriver: newFake()}
		link(d)
		return Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
	}
	suite, options := makeSpec(t)
	options.Update = true
	suite.App.Quit = &spec.Quit{File: "out/victim", Timeout: dur("1s")}
	if r := run(suite, options); !r.Execution || !strings.Contains(r.Error, "escapes the scenario workdir through a symbolic link") {
		t.Fatalf("quit file through a link: %+v", r)
	}
	// #nosec G304 -- The file lies in this test's temporary directory.
	if data, err := os.ReadFile(victim); err != nil || string(data) != "keep" {
		t.Fatalf("file outside the workdir changed: %q %v", data, err)
	}
	suite.App.Quit = nil
	suite.App.Idle = &spec.Idle{File: "out/ready", Equals: new("idle"), Timeout: dur("1s")}
	if r := run(suite, options); !r.Execution || !strings.Contains(r.Error, "escapes the scenario workdir through a symbolic link") {
		t.Fatalf("app.idle through a link: %+v", r)
	}
	suite.App.Idle = nil
	suite.Scenarios[0].Steps = append([]spec.Step{{Wait: &spec.Wait{File: "out/ready", Equals: new("idle"), Timeout: dur("1s")}}}, suite.Scenarios[0].Steps...)
	if r := run(suite, options); !r.Execution || !strings.Contains(r.Error, "escapes the scenario workdir through a symbolic link") {
		t.Fatalf("wait.file through a link: %+v", r)
	}
}

// TestLaunchErrorKeepsExpandedValuesOut proves a command that no longer
// tokenizes after its references are expanded, as when a secret holds a
// quote, is reported with the command as written, so the value never
// reaches the console, report.json or annotations.
func TestLaunchErrorKeepsExpandedValuesOut(t *testing.T) {
	t.Setenv("KAGO_TEST_SECRET", "s3cr'et")
	suite, options := makeSpec(t)
	suite.App.Command, suite.App.Shell = new("app --token ${env:KAGO_TEST_SECRET}"), nil
	f := newFake()
	r := runFake(t, suite, options, f)
	want := `KGO4002: app.command "app --token ${env:KAGO_TEST_SECRET}" does not tokenize after expanding its references: cannot parse command: invalid command line string (kago explain KGO4002)`
	if r.Error != want || !r.Execution {
		t.Fatalf("error\n%q\nwant\n%q", r.Error, want)
	}
}

// TestWorkdirRemoveReturnsAPermanentErrorAtOnce checks that a work
// directory that cannot be deleted for a reason other than a Windows file
// in use fails at once: only Windows retries, and only while a file is in use.
func TestWorkdirRemoveReturnsAPermanentErrorAtOnce(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a directory without write permission blocks deletion only for an ordinary user on Unix")
	}
	work, err := openWorkdir()
	if err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(work.dir, "locked")
	if err := os.MkdirAll(filepath.Join(locked, "inner"), 0700); err != nil {
		t.Fatal(err)
	}
	// #nosec G302 -- A test directory needs search permission; without write permission its entries cannot be deleted.
	if err := os.Chmod(locked, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// #nosec G302 -- The test directory gets its owner's write permission back so it can be removed.
		if err := os.Chmod(locked, 0700); err != nil {
			t.Error(err)
		}
		if err := os.RemoveAll(work.dir); err != nil {
			t.Error(err)
		}
	})
	start := time.Now()
	if err := work.remove(); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("remove %v, want the permission error", err)
	}
	if elapsed := time.Since(start); elapsed > removeAtOnce {
		t.Fatalf("remove took %v; a permanent error must not be retried", elapsed)
	}
}

// removeAtOnce bounds how long a deletion that is not retried may take.
const removeAtOnce = 500 * time.Millisecond
