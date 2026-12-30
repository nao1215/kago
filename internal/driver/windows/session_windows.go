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

	win "golang.org/x/sys/windows"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/process"
)

// Platform names the baseline namespace of approved images this driver captures.
const Platform = "windows"

// Scale is the display scale the session captures at.
func (s *session) Scale() driver.Scale { return s.scale }

// checkDPI fails once the monitor left the DPI the session started at:
// approved images, masks and the subject's size all assume that one.
func (s *session) checkDPI() error {
	dpi, err := monitorDPI()
	if err != nil {
		return diag.Platform.Errorf("reading the display scale: %w", err)
	}
	if dpi != s.dpi {
		return diag.Platform.Errorf("the display changed from %d DPI (%d%%) to %d DPI (%d%%) during the run; kago compares images at the scale a run starts at", s.dpi, s.scale, dpi, driver.ScaleOfDPI(dpi))
	}
	return nil
}

// The session implements the driver contract and its optional debug state.
var (
	_ driver.Driver    = (*session)(nil)
	_ driver.Inspector = (*session)(nil)
	_ driver.Scaled    = (*session)(nil)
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
	driver.Recording
	// width and height are the client size in logical pixels; scale
	// converts them and input coordinates to device pixels.
	width, height int
	// dpi is the monitor's DPI when the session started; scale is its
	// percent, rounded, which converts coordinates. Captures render at dpi
	// itself: at a custom DPI the percent does not round-trip.
	dpi     int
	scale   driver.Scale
	timeout time.Duration
	options Options
	job     *job
	monitor *monitor
	input   *sender
	app     *process.Child
	appLog  *process.Log
	sel     selection
	// sampling runs watch, which signals Changes, as the monitor's window
	// events and interrupt do.
	sampling kit.Watch
	closed   chan struct{}
}

// New prepares a session whose application client area is width by height:
// a job for the application, the hooks that watch the desktop's input and
// windows, the input thread, and the sampling that signals Changes.
func New(ctx context.Context, width, height int, options Options) (driver.Driver, error) {
	if err := gui.CheckSize(width, height); err != nil {
		return nil, err
	}
	// Physical pixels everywhere, for the DPI read and every rectangle.
	// The call fails when the process already chose an awareness, which is fine.
	value(procSetProcessDpiAwarenessContext, awarenessPerMonV2)
	dpi, err := monitorDPI()
	if err != nil {
		return nil, diag.Platform.Errorf("reading the display scale: %w", err)
	}
	s := &session{width: width, height: height, dpi: dpi, scale: driver.ScaleOfDPI(dpi), timeout: driver.OperationTimeout(ctx), options: options, appLog: process.NewLog(), sampling: kit.NewWatch(), closed: make(chan struct{})}
	if s.job, err = newJob(); err != nil {
		return nil, err
	}
	if s.monitor, err = startMonitor(s.sampling.Notify, s.interrupt); err != nil {
		return nil, errors.Join(err, s.job.close())
	}
	if s.input, err = startSender(options.BlockInput); err != nil {
		s.monitor.stop()
		return nil, errors.Join(err, s.job.close())
	}
	s.sampling.Start(ctx, s.watch)
	return s, nil
}

// interrupt runs on the hook thread when human input arrived. It must
// return at once: it releases the held keys and buttons on the input thread
// and wakes a waiting engine, whose next operation reports the input.
func (s *session) interrupt() {
	go func() {
		// A failed release leaves keys down, which only a person can see; the
		// run already stops with the human input error.
		if err := s.input.do(context.Background(), s.input.releaseAll); err != nil {
			s.sampling.Notify()
		}
	}()
	s.sampling.Notify()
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
func (s *session) Changes() <-chan struct{} { return s.sampling.Changes() }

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
	s.sampling.Stop()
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

// Stop posts closeRequest to the application's shown windows unless the
// engine asked it to quit, then ends it as kit.Stop does: it terminates
// the job after the grace. It still runs after human input stopped the
// session, so the application ends the same way.
func (s *session) Stop(ctx context.Context, quit time.Duration) (driver.Exit, error) {
	return kit.Stop(ctx, s.app, quit, closeRequest, s.closeWindows)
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
		"application_log": s.appLog.String(), "capture_rule": "addressed window with the application's windows above it", "size": []int{s.width, s.height}, "scale": int(s.scale),
		"subject_window": uint64(s.sel.subject), "window": uint64(addressed), "captured_window": uint64(s.sel.captured), "captured_window_title": windowText(s.sel.captured),
		"input_focus": uint64(foreground), "active_window": s.ActiveClient(), "window_exists": false, "application_windows": describe(windows),
		"injected_events": s.monitor.injected.Load(), "hidden_windows_seen": s.monitor.hiddenCount(), "block_input": s.options.BlockInput,
	}
	if err := s.monitor.interrupted(); err != nil {
		state["human_input"] = err.Error()
	}
	if ids, err := s.job.processes(); err == nil {
		state["processes"] = ids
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

// Output returns the application's output and its change notifications.
func (s *session) Output() (string, <-chan struct{}) { return s.appLog.String(), s.appLog.Changed }
