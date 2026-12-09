//go:build darwin

// Package macos drives applications on the macOS desktop with real input:
// Quartz events reach the frontmost application as a keyboard and mouse
// would, screencapture captures each window, and the application runs in a
// process group kago owns. Everything that needs a system framework goes
// through one osascript process running bridge.js, so kago needs no cgo.
package macos

import (
	"context"
	"errors"
	"image"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
	"golang.org/x/sys/unix"
)

// Platform names the baseline namespace of approved images this driver captures.
const Platform = "macos"

// The session implements the driver contract and its optional debug state.
var (
	_ driver.Driver    = (*session)(nil)
	_ driver.Inspector = (*session)(nil)
)

// Factory returns a driver.Factory of sessions.
func Factory() driver.Factory {
	return func(ctx context.Context, width, height int) (driver.Driver, error) {
		return New(ctx, width, height)
	}
}

type session struct {
	width, height int
	timeout       time.Duration
	bridge        *bridge
	app           *process.Child
	appLog        *process.Log
	sel           selection
	// group is the application's process group, 0 before launch; the
	// sampling goroutine reads it too.
	group atomic.Int64
	// insets caches the title bar inset of each window kago measured.
	insetsMu sync.Mutex
	insets   map[uint32]int
	// slowCapture is set once the bridge could not copy a window, so
	// captures and samples go through screencapture.
	slowCapture atomic.Bool
	// placedBy is how the last place request set a frame, as place.js
	// prints it.
	placedBy atomic.Pointer[string]
	// hidBaseline holds the HID system's counters when the session
	// started; human holds the KGO4006 error once they moved.
	hidBaseline hidCounts
	human       atomic.Pointer[error]
	changes     chan struct{}
	stopWatch   context.CancelFunc
	watched     chan struct{}
	closed      chan struct{}
}

// New prepares a session whose application client area is width by height:
// the bridge, and the sampling that signals Changes.
func New(ctx context.Context, width, height int) (driver.Driver, error) {
	if err := driver.CheckSize(width, height); err != nil {
		return nil, err
	}
	b, err := startBridge(ctx)
	if err != nil {
		return nil, err
	}
	s := &session{width: width, height: height, timeout: driver.OperationTimeout(ctx), bridge: b, appLog: process.NewLog(), insets: map[uint32]int{}, changes: make(chan struct{}, 1), closed: make(chan struct{})}
	if s.hidBaseline, err = s.readHID(ctx); err != nil {
		return nil, errors.Join(err, b.close())
	}
	watch, stop := context.WithCancel(context.WithoutCancel(ctx))
	s.stopWatch, s.watched = stop, make(chan struct{})
	go func() {
		defer close(s.watched)
		s.watch(watch)
	}()
	return s, nil
}

// bounded runs one driver operation within the operation timeout, unless
// human input stopped the session. Human input during a failed operation
// replaces its error; after one that succeeded, the next operation reports
// it.
func (s *session) bounded(ctx context.Context, op func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if err := s.humanInput(ctx); err != nil {
		return err
	}
	err := op(ctx)
	if err != nil && s.humanInput(context.WithoutCancel(ctx)) != nil {
		if human := s.human.Load(); human != nil {
			return *human
		}
	}
	return err
}

// Changes reports changed window lists and changed pixels of the
// application's windows; it closes when the session closes.
func (s *session) Changes() <-chan struct{} { return s.changes }

// notify signals Changes without blocking; one pending signal covers many changes.
func (s *session) notify() {
	select {
	case s.changes <- struct{}{}:
	default:
	}
}

// Close ends the application's process group and the bridge.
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
	s.stopWatch()
	<-s.watched
	return errors.Join(append(failures, s.bridge.close())...)
}

// processes returns the processes of the application's group, none before launch.
func (s *session) processes() ([]int, error) {
	group := s.group.Load()
	if group == 0 {
		return nil, nil
	}
	return groupProcesses(int(group))
}

// Memory sums the resident sizes of the group's processes.
func (s *session) Memory(ctx context.Context) (rss uint64, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		if s.app == nil {
			return errors.New("application not launched")
		}
		pids, err := s.processes()
		if err != nil {
			return err
		}
		rss, err = residentMemory(ctx, pids)
		return err
	})
	return rss, err
}

// closeRequest names the close request in macOS terms.
const closeRequest = "AXPress of the close button"

// closeGrace is how long Stop waits after the close request.
const closeGrace = time.Second

// Stop presses the close button of the application's windows unless the
// engine asked it to quit, waits for every process of the group to exit,
// and signals the group after the grace: SIGTERM, then SIGKILL.
func (s *session) Stop(ctx context.Context, quit time.Duration) (driver.Exit, error) {
	if s.app == nil {
		return driver.Exit{}, nil
	}
	var exit driver.Exit
	grace := quit
	if quit == 0 {
		exit.Request, exit.Grace, grace = closeRequest, closeGrace, closeGrace
		pressed, err := s.closeWindows(ctx)
		if err != nil {
			return exit, err
		}
		if pressed == 0 {
			grace, exit.Unrequested = 0, true
		}
	}
	wait, cancel := context.WithTimeout(ctx, grace)
	defer cancel()
	s.app.AwaitExit(wait)
	terminated, killed, err := s.app.Stop()
	switch {
	case killed:
		exit.Signal = "SIGTERM, then SIGKILL"
	case terminated:
		exit.Signal = "SIGTERM"
	}
	if code, signal, exited := s.app.OwnStatus(); exited {
		exit.Code = code
		if signal != 0 {
			exit.Crash = unix.SignalName(signal)
		}
	}
	return exit, err
}

// closeWindows presses the close button of every window of the group and
// returns how many it pressed.
func (s *session) closeWindows(ctx context.Context) (int, error) {
	pids, err := s.processes()
	if err != nil || len(pids) == 0 {
		return 0, err
	}
	var pressed int
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	err = s.bridge.call(ctx, "close", map[string]any{"pids": pids}, &pressed)
	return pressed, err
}

// Inspect reports the windows, the selection, the addressed window's
// geometry, the frontmost application and the pointer, under the other
// drivers' names where one exists. It only reads state.
func (s *session) Inspect(ctx context.Context) (state map[string]any, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		windows, err := s.listWindows(ctx)
		if err != nil {
			return err
		}
		addressed := s.addressed()
		state = map[string]any{
			"application_log": s.appLog.String(), "capture_rule": "addressed window with the application's windows above it", "size": []int{s.width, s.height},
			"subject_window": uint64(s.sel.subject), "window": uint64(addressed), "captured_window": uint64(s.sel.captured),
			"active_window": s.ActiveClient(), "window_exists": false, "application_windows": describe(windows), "bridge_log": s.bridge.out.log(),
		}
		if pids, err := s.processes(); err == nil {
			state["group_processes"] = pids
		}
		if human := s.human.Load(); human != nil {
			state["human_input"] = (*human).Error()
		}
		if placed := s.placedBy.Load(); placed != nil {
			state["placed_by"] = *placed
		}
		var front int
		if s.bridge.call(ctx, "frontmost", nil, &front) == nil {
			state["frontmost_process"] = front
		}
		var origin image.Point
		for _, w := range windows {
			if w.id == addressed {
				state["window_exists"], state["window_shown"], state["window_title"], state["client_size"], state["origin"] = true, w.shown, w.title, []int{w.client.Dx(), w.client.Dy()}, []int{w.client.Min.X, w.client.Min.Y}
				origin = w.client.Min
			}
		}
		var at point
		if s.bridge.call(ctx, "cursor", nil, &at) == nil {
			state["pointer_root"] = []int{at.X, at.Y}
			if state["window_exists"] == true {
				state["pointer_client"] = []int{at.X - origin.X, at.Y - origin.Y}
			}
		}
		return nil
	})
	return state, err
}

// environment returns base with overrides applied: an overridden key keeps
// only its new value.
func environment(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if _, ok := overrides[key]; !ok {
			out = append(out, entry)
		}
	}
	for key, value := range overrides {
		out = append(out, key+"="+value)
	}
	return out
}
