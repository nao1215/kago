//go:build linux

package wayland

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linuxhost"
	"github.com/nao1215/kago/internal/process"
	"golang.org/x/sys/unix"
)

const (
	// socketPoll spaces queries of the runtime directory, the layout tree
	// and the application's sockets.
	socketPoll = 10 * time.Millisecond
	// closeGrace is how long Stop waits after asking the windows to close.
	closeGrace = time.Second
	// closeRequest names the close request in Wayland's terms.
	closeRequest = "xdg_toplevel.close"
)

// windows tracks which sway containers the session addresses.
type windows struct {
	// title filters the subject's title; nil accepts any.
	title *regexp.Regexp
	// subject is the pinned application window, 0 before discovery.
	subject int64
	// selected is the window of the current step: the subject, or the
	// active window a step selected.
	selected int64
	// sized records the windows kago has moved and resized.
	sized map[int64]bool
}

// applicationViews returns the windows of the application's processes.
func (s *session) applicationViews(ctx context.Context) ([]node, error) {
	root, err := s.ipc.tree(ctx)
	if err != nil || s.app == nil {
		return nil, err
	}
	members, err := linuxhost.GroupMembers(ctx, "/proc", s.app.PID())
	if err != nil {
		return nil, err
	}
	var views []node
	for _, v := range root.views() {
		if slices.Contains(members, v.PID) {
			views = append(views, v)
		}
	}
	return views, nil
}

// Launch starts the application and waits for its first window, which it
// moves to the output's origin and sizes to the output.
func (s *session) Launch(ctx context.Context, app driver.App) error {
	return s.bounded(ctx, func(timeout context.Context) error { return s.launch(ctx, timeout, app) })
}

func (s *session) launch(ctx, timeout context.Context, app driver.App) error {
	s.windows = windows{sized: map[int64]bool{}}
	if app.WindowTitle != "" {
		pattern, err := regexp.Compile(app.WindowTitle)
		if err != nil {
			return err
		}
		s.windows.title = pattern
	}
	env := linuxhost.Environment(s.env, app.Env)
	// Display routing cannot be overridden by application environment entries.
	env = linuxhost.Environment(env, map[string]string{
		"WAYLAND_DISPLAY": envValue(s.env, "WAYLAND_DISPLAY"), "XDG_RUNTIME_DIR": s.runtime, "DISPLAY": "",
		"GDK_BACKEND": "wayland", "QT_QPA_PLATFORM": "wayland", "SDL_VIDEODRIVER": "wayland",
		"ELECTRON_OZONE_PLATFORM_HINT": "wayland", "MOZ_ENABLE_WAYLAND": "1",
	})
	child, err := process.Start(ctx, app.Command, app.Args, env, app.Dir, s.appLog, linuxhost.OwnedProcess())
	if err != nil {
		return err
	}
	s.app = child
	if err := s.refreshSubject(timeout); err != nil {
		return fmt.Errorf("window discovery: %w; window_title=%q; application output: %s", err, app.WindowTitle, s.appLog.String())
	}
	s.windows.selected = s.windows.subject
	return nil
}

func envValue(env []string, key string) string {
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, key+"="); ok {
			return value
		}
	}
	return ""
}

// refreshSubject waits until a subject window exists, choosing the oldest
// application window whose title matches when the subject is gone, and
// sizes it to the output once.
func (s *session) refreshSubject(ctx context.Context) error {
	var subject node
	err := linuxhost.Poll(ctx, socketPoll, func() (bool, error) {
		views, err := s.applicationViews(ctx)
		if err != nil {
			return false, err
		}
		for _, v := range views {
			if v.ID == s.windows.subject {
				subject = v
				return true, nil
			}
		}
		for _, v := range views {
			if s.windows.title == nil || s.windows.title.MatchString(v.Name) {
				subject, s.windows.subject = v, v.ID
				return true, nil
			}
		}
		if s.app.AwaitExit(doneContext()) {
			return false, fmt.Errorf("application exited without a window: %w", s.app.Wait())
		}
		return false, nil
	}, nil)
	if err != nil {
		return err
	}
	if s.windows.sized[subject.ID] {
		return nil
	}
	if err := s.fit(ctx, subject.ID); err != nil {
		return err
	}
	s.windows.sized[subject.ID] = true
	return nil
}

// doneContext is an ended context: AwaitExit with it reports, without
// waiting, whether the process already exited.
func doneContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// fit moves the window to the origin, sizes it to the output and waits
// until its client area covers the output.
func (s *session) fit(ctx context.Context, id int64) error {
	command := fmt.Sprintf("[con_id=%d] floating enable, border none, resize set width %d px height %d px, move absolute position 0 0, focus", id, s.width, s.height)
	if err := s.ipc.command(ctx, command); err != nil {
		return err
	}
	want := rect{Width: s.width, Height: s.height}
	var got rect
	err := linuxhost.Poll(ctx, socketPoll, func() (bool, error) {
		v, ok, err := s.view(ctx, id)
		if err != nil || !ok {
			return false, err
		}
		got = v.client()
		return got == want, nil
	}, nil)
	if err != nil {
		return &driver.SizeError{Requested: [2]int{s.width, s.height}, Observed: [2]int{got.Width, got.Height}, Err: err}
	}
	return nil
}

// view returns the window with the container id, if it still exists.
func (s *session) view(ctx context.Context, id int64) (node, bool, error) {
	root, err := s.ipc.tree(ctx)
	if err != nil {
		return node{}, false, err
	}
	for _, v := range root.views() {
		if v.ID == id {
			return v, true, nil
		}
	}
	return node{}, false, nil
}

// SelectWindow selects the subject or the focused application window
// other than the subject for one step.
func (s *session) SelectWindow(ctx context.Context, target driver.Window) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		if err := s.refreshSubject(ctx); err != nil {
			return err
		}
		switch target {
		case "", driver.Subject:
			s.windows.selected = s.windows.subject
			return nil
		case driver.Active:
		default:
			return fmt.Errorf("unknown window selection %q", target)
		}
		var views []node
		err := linuxhost.Poll(ctx, socketPoll, func() (bool, error) {
			var err error
			views, err = s.applicationViews(ctx)
			if err != nil {
				return false, err
			}
			for _, v := range views {
				if v.Focused && v.ID != s.windows.subject {
					s.windows.selected = v.ID
					return true, nil
				}
			}
			return false, nil
		}, func(err error) error {
			return fmt.Errorf("window: %s found no focused application window other than the subject %d (windows: %s): %w", driver.Active, s.windows.subject, describe(views), err)
		})
		return err
	})
}

func describe(views []node) string {
	parts := make([]string, 0, len(views))
	for _, v := range views {
		r := v.client()
		parts = append(parts, fmt.Sprintf("%d %q %dx%d+%d+%d focused=%t", v.ID, v.Name, r.Width, r.Height, r.X, r.Y, v.Focused))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// ActiveClient returns the focused window's container id, 0 for none.
func (s *session) ActiveClient() uint64 {
	var id uint64
	err := s.bounded(context.Background(), func(ctx context.Context) error {
		root, err := s.ipc.tree(ctx)
		if err != nil {
			return err
		}
		for _, v := range root.views() {
			if v.Focused {
				// #nosec G115 -- sway container ids are positive.
				id = uint64(v.ID)
			}
		}
		return nil
	})
	if err != nil {
		// The engine compares activations before and after settling; an
		// unanswered query reads as no active window, as in the X11 driver.
		return 0
	}
	return id
}

// target returns the selected window's client area, waiting for it to
// exist when ctx allows.
func (s *session) target(ctx context.Context) (rect, error) {
	if s.windows.selected == s.windows.subject {
		if err := s.refreshSubject(ctx); err != nil {
			return rect{}, err
		}
		s.windows.selected = s.windows.subject
	}
	v, ok, err := s.view(ctx, s.windows.selected)
	if err != nil {
		return rect{}, err
	}
	if !ok {
		return rect{}, driver.ErrWindowUnavailable
	}
	return v.client(), nil
}

// Stop asks the application's windows to close unless the engine asked
// the application to quit, waits for its process group, then signals it.
func (s *session) Stop(ctx context.Context, quit time.Duration) (driver.Exit, error) {
	if s.app == nil {
		return driver.Exit{}, nil
	}
	var exit driver.Exit
	grace := quit
	if quit == 0 {
		exit.Request, exit.Grace, grace = closeRequest, closeGrace, closeGrace
		var sent int
		err := s.bounded(ctx, func(ctx context.Context) error {
			views, err := s.applicationViews(ctx)
			if err != nil {
				return err
			}
			for _, v := range views {
				if err := s.ipc.command(ctx, fmt.Sprintf("[con_id=%d] kill", v.ID)); err != nil {
					return err
				}
				sent++
			}
			return nil
		})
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

// ignoreClosed drops the error of closing a connection already closed.
func ignoreClosed(err error) error {
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
