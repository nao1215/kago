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
	// subject is the scenario's application window, 0 before discovery.
	subject int64
	// seen is the highest container id in the tree when the subject was
	// last found there.
	seen int64
	// selected is the window a step selected with window: active; 0
	// addresses the subject.
	selected int64
	// sized records the windows kago has moved and resized.
	sized map[int64]bool
}

// observe applies the identity rules of driver.Driver.SelectWindow to the
// application's windows in the tree. sway destroys a window's container when
// the window unmaps and creates one with a new id when it maps again, so the
// tree cannot tell a hidden subject from a closed one. A subject in the tree
// keeps its identity. One missing from it counts as hidden: a window that was
// in the tree when the subject was last found, such as a dialog over it,
// never replaces it. The oldest matching window that appeared since, the
// smallest container id, does: the subject shown again, or the window the
// application replaced it with. A selected window that left the tree gives
// the step back to the subject.
func (w *windows) observe(views []node) {
	present := func(id int64) bool {
		return id != 0 && slices.ContainsFunc(views, func(v node) bool { return v.ID == id })
	}
	if !present(w.subject) {
		var next int64
		for _, v := range views {
			if v.ID > w.seen && (w.title == nil || w.title.MatchString(v.Name)) && (next == 0 || v.ID < next) {
				next = v.ID
			}
		}
		if next != 0 {
			w.subject = next
		}
	}
	if present(w.subject) {
		for _, v := range views {
			w.seen = max(w.seen, v.ID)
		}
	}
	if !present(w.selected) {
		w.selected = 0
	}
}

// addressed is the container id of the window the step addresses.
func (w *windows) addressed() int64 {
	if w.selected != 0 {
		return w.selected
	}
	return w.subject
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
	if _, err := s.target(timeout); err != nil {
		return fmt.Errorf("window discovery: %w; window_title=%q; application output: %s", err, app.WindowTitle, s.appLog.String())
	}
	// The first window gets the keyboard focus once; later operations
	// move the focus only to deliver keys.
	return s.ipc.command(timeout, fmt.Sprintf("[con_id=%d] focus", s.windows.subject))
}

func envValue(env []string, key string) string {
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, key+"="); ok {
			return value
		}
	}
	return ""
}

// locate reads the application's windows once, applies the identity rules
// and returns the window the step addresses when it is in the tree.
func (s *session) locate(ctx context.Context) (node, bool, error) {
	views, err := s.applicationViews(ctx)
	if err != nil {
		return node{}, false, err
	}
	s.windows.observe(views)
	id := s.windows.addressed()
	for _, v := range views {
		if id != 0 && v.ID == id {
			return v, true, nil
		}
	}
	return node{}, false, nil
}

// applicationGone reports that the launched process and every process left
// in its process group exited. A launcher that exits after starting the
// application in its group is not gone.
func (s *session) applicationGone() bool {
	return s.app != nil && !s.app.Running()
}

// fit moves the window to the origin, sizes it to the output and waits
// until its client area covers the output. It leaves the focus alone.
func (s *session) fit(ctx context.Context, id int64) error {
	command := fmt.Sprintf("[con_id=%d] floating enable, border none, resize set width %d px height %d px, move absolute position 0 0", id, s.width, s.height)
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
// other than the subject for one step. It waits for the focused window, not
// for the subject.
func (s *session) SelectWindow(ctx context.Context, target driver.Window) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		s.windows.selected = 0
		switch target {
		case "", driver.Subject:
			// The subject can stay hidden while another window is active;
			// every operation that needs it waits for it.
			_, _, err := s.locate(ctx)
			return err
		case driver.Active:
		default:
			return fmt.Errorf("unknown window selection %q", target)
		}
		var views []node
		return linuxhost.Poll(ctx, socketPoll, func() (bool, error) {
			var err error
			if views, err = s.applicationViews(ctx); err != nil {
				return false, err
			}
			s.windows.observe(views)
			for _, v := range views {
				if v.Focused && v.ID != s.windows.subject {
					s.windows.selected = v.ID
					return true, nil
				}
			}
			if s.applicationGone() {
				return false, fmt.Errorf("window: %s: application exited without a window other than the subject: %w", driver.Active, s.app.Wait())
			}
			return false, nil
		}, func(err error) error {
			return fmt.Errorf("window: %s found no focused application window other than the subject %d (windows: %s): %w", driver.Active, s.windows.subject, describe(views), err)
		})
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

// target returns the client area of the window the step addresses. It
// waits for the window to be in the tree, except under
// driver.WithoutWindowWait, where a missing window returns
// driver.ErrWindowUnavailable at once, and fails once the application exited.
// A subject kago has not sized yet is moved to the origin and sized to the
// output first.
func (s *session) target(ctx context.Context) (rect, error) {
	var v node
	err := linuxhost.Poll(ctx, socketPoll, func() (bool, error) {
		found, ok, err := s.locate(ctx)
		if err != nil || ok {
			v = found
			return ok, err
		}
		if s.applicationGone() {
			return false, fmt.Errorf("application exited without a window: %w", s.app.Wait())
		}
		if !driver.WaitsForWindow(ctx) {
			return false, driver.ErrWindowUnavailable
		}
		return false, nil
	}, nil)
	if err != nil {
		return rect{}, err
	}
	if v.ID != s.windows.subject || s.windows.sized[v.ID] {
		return v.client(), nil
	}
	if err := s.fit(ctx, v.ID); err != nil {
		return rect{}, err
	}
	s.windows.sized[v.ID] = true
	return rect{Width: s.width, Height: s.height}, nil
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
			// A window can close between the tree and its request; sway
			// then reports no matching node, and the others still count.
			for _, v := range views {
				if s.ipc.command(ctx, fmt.Sprintf("[con_id=%d] kill", v.ID)) == nil {
					sent++
				}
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
