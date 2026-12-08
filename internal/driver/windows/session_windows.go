//go:build windows

// Package windows drives applications on the interactive Windows desktop
// with real input: SendInput reaches the foreground window as a keyboard and
// mouse would, low-level hooks stop the run when input kago did not send
// arrives, a job object owns the application's processes, and PrintWindow
// captures each window.
package windows

import (
	"context"
	"errors"
	"time"
	"unsafe"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
	win "golang.org/x/sys/windows"
)

// Platform names the baseline namespace of approved images this driver captures.
const Platform = "windows"

// The session implements the driver contract and its optional debug state.
var (
	_ driver.Driver    = (*session)(nil)
	_ driver.Inspector = (*session)(nil)
)

// Options configures the sessions a Factory creates.
type Options struct {
	// BlockInput blocks the keyboard and mouse for every application while
	// a session runs, which only an elevated kago may do.
	BlockInput bool
}

// Elevated reports whether kago runs elevated, as BlockInput needs.
func Elevated() bool { return win.GetCurrentProcessToken().IsElevated() }

// Factory returns a driver.Factory of sessions with options.
func Factory(options Options) driver.Factory {
	return func(ctx context.Context, width, height int) (driver.Driver, error) {
		return New(ctx, width, height, options)
	}
}

type session struct {
	width, height int
	timeout       time.Duration
	options       Options
	job           *job
	monitor       *monitor
	input         *sender
	app           *process.Child
	appLog        *process.Log
	sel           selection
	changes       chan struct{}
	stopWatch     context.CancelFunc
	watched       chan struct{}
	closed        chan struct{}
}

// New prepares a session whose application client area is width by height:
// a job for the application, the hooks that watch the desktop's input and
// windows, the input thread, and the sampling that signals Changes.
func New(ctx context.Context, width, height int, options Options) (driver.Driver, error) {
	if err := driver.CheckSize(width, height); err != nil {
		return nil, err
	}
	// Physical pixels everywhere; fit rejects a window that is not at 100%.
	// The call fails when the process already chose an awareness, which is fine.
	value(procSetProcessDpiAwarenessContext, awarenessPerMonV2)
	s := &session{width: width, height: height, timeout: driver.OperationTimeout(ctx), options: options, appLog: process.NewLog(), changes: make(chan struct{}, 1), closed: make(chan struct{})}
	var err error
	if s.job, err = newJob(); err != nil {
		return nil, err
	}
	if s.monitor, err = startMonitor(s.notify, s.interrupt); err != nil {
		return nil, errors.Join(err, s.job.close())
	}
	if s.input, err = startSender(options.BlockInput); err != nil {
		s.monitor.stop()
		return nil, errors.Join(err, s.job.close())
	}
	watch, stop := context.WithCancel(context.WithoutCancel(ctx))
	s.stopWatch, s.watched = stop, make(chan struct{})
	go func() {
		defer close(s.watched)
		s.watch(watch)
	}()
	return s, nil
}

// interrupt runs on the hook thread when human input arrived. It must
// return at once: it releases the held keys and buttons on the input thread
// and wakes a waiting engine, whose next operation reports the input.
func (s *session) interrupt() {
	go func() {
		// A failed release leaves keys down, which only a person can see; the
		// run already stops with the human input error.
		if err := s.input.do(s.input.releaseAll); err != nil {
			s.notify()
		}
	}()
	s.notify()
}

// bounded runs one driver operation within the operation timeout, unless
// human input already stopped the session.
func (s *session) bounded(ctx context.Context, op func(context.Context) error) error {
	if err := s.monitor.interrupted(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	err := op(ctx)
	if interrupted := s.monitor.interrupted(); interrupted != nil && err != nil {
		return interrupted
	}
	return err
}

// Changes reports window events and changed screen samples of the
// application's windows; it closes when the session closes.
func (s *session) Changes() <-chan struct{} { return s.changes }

// Close ends the application's processes, releases held input, lifts a
// block and removes the hooks.
func (s *session) Close() error {
	select {
	case <-s.closed:
		return nil
	default:
		close(s.closed)
	}
	var failures []error
	if s.app != nil {
		_, _, err := s.app.Stop()
		failures = append(failures, err)
	}
	s.input.stop()
	s.monitor.stop()
	s.stopWatch()
	<-s.watched
	return errors.Join(append(failures, s.job.close())...)
}

// Memory sums the working sets of the job's processes.
func (s *session) Memory(ctx context.Context) (rss uint64, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		if s.app == nil {
			return errors.New("application not launched")
		}
		rss, err = s.job.memory(ctx)
		return err
	})
	return rss, err
}

// closeRequest names the close request in Windows terms.
const closeRequest = "WM_CLOSE"

// terminateRequest names how Stop ends the processes left after the grace.
const terminateRequest = "TerminateJobObject"

// closeGrace is how long Stop waits after the close request.
const closeGrace = time.Second

// Stop posts closeRequest to the application's shown windows unless the
// engine asked it to quit, waits for every process of the job to exit, and
// terminates the job after the grace. It still runs after human input
// stopped the session, so the application ends the same way.
func (s *session) Stop(ctx context.Context, quit time.Duration) (driver.Exit, error) {
	if s.app == nil {
		return driver.Exit{}, nil
	}
	var exit driver.Exit
	grace := quit
	if quit == 0 {
		exit.Request, exit.Grace, grace = closeRequest, closeGrace, closeGrace
		sent, err := s.closeWindows()
		if err != nil {
			return exit, err
		}
		if sent == 0 {
			grace, exit.Unrequested = 0, true
		}
	}
	wait, cancel := context.WithTimeout(ctx, grace)
	defer cancel()
	s.app.AwaitExit(wait)
	terminated, _, err := s.app.Stop()
	if terminated {
		exit.Signal = terminateRequest
	}
	if code, _, exited := s.app.OwnStatus(); exited {
		exit.Code, exit.Crash = exitStatus(code)
	}
	return exit, err
}

// closeWindows posts closeRequest to every shown window of the job and
// returns how many accepted it; a window that closed meanwhile is skipped.
func (s *session) closeWindows() (int, error) {
	windows, err := s.listWindows()
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, w := range windows {
		if !w.shown {
			continue
		}
		if value(procPostMessageW, uintptr(w.hwnd), messageClose, 0, 0) != 0 {
			sent++
		}
	}
	return sent, nil
}

// Inspect reports the windows, the selection, the addressed window's
// geometry, the foreground window, the pointer, the hooks' counts and the
// desktop settings that change pixels, under the X11 driver's names where
// one exists. It only reads state: it never waits for, selects or sizes a
// window.
func (s *session) Inspect(ctx context.Context) (state map[string]any, err error) {
	err = s.bounded(ctx, func(context.Context) error {
		windows, err := s.listWindows()
		if err != nil {
			return err
		}
		state = s.inspect(windows)
		return nil
	})
	return state, err
}

func (s *session) inspect(windows []appWindow) map[string]any {
	addressed := s.addressed()
	foreground := win.GetForegroundWindow()
	state := map[string]any{
		"application_log": s.appLog.String(), "capture_rule": "addressed window with the application's windows above it", "size": []int{s.width, s.height},
		"subject_window": uint64(s.sel.subject), "window": uint64(addressed), "captured_window": uint64(s.sel.captured), "captured_window_title": windowText(s.sel.captured),
		"input_focus": uint64(foreground), "active_window": s.ActiveClient(), "window_exists": false, "application_windows": describe(windows),
		"injected_events": s.monitor.injected.Load(), "hidden_windows_seen": s.monitor.hiddenCount(), "block_input": s.options.BlockInput,
	}
	if err := s.monitor.interrupted(); err != nil {
		state["human_input"] = err.Error()
	}
	if ids, err := s.job.processes(); err == nil {
		state["job_processes"] = ids
	}
	var origin point
	for _, w := range windows {
		if w.hwnd != addressed {
			continue
		}
		dpi := value(procGetDpiForWindow, uintptr(w.hwnd))
		state["window_exists"], state["window_shown"], state["window_title"], state["client_size"], state["origin"], state["dpi"] = true, w.shown, w.title, []int{w.client.Dx(), w.client.Dy()}, []int{w.client.Min.X, w.client.Min.Y}, dpi
		// #nosec G115 -- Screen coordinates are 32-bit.
		origin = point{int32(w.client.Min.X), int32(w.client.Min.Y)}
	}
	var at point
	// #nosec G103 -- GetCursorPos writes the POINT it is given.
	if check(procGetCursorPos, uintptr(unsafe.Pointer(&at))) == nil {
		state["pointer_root"] = []int32{at.x, at.y}
		if state["window_exists"] == true {
			state["pointer_client"] = []int32{at.x - origin.x, at.y - origin.y}
		}
	}
	return state
}
