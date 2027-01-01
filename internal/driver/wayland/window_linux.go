//go:build linux

package wayland

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/process"
)

// closeRequest names the close request in Wayland's terms.
const closeRequest = "xdg_toplevel.close"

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
	// size is the current subject client size in logical pixels.
	size [2]int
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

// applicationViews returns every window in sway's tree, none before
// Launch. The private sway shows only the application, so each window is
// the application's, also one a launcher that left the process group or a
// D-Bus activated process opened, as every client of the X11 driver's
// display is. It reads only the tree: the subject's identity rests on
// container ids, so no window lookup reads /proc.
func (s *session) applicationViews(ctx context.Context) ([]node, error) {
	root, err := s.ipc.tree(ctx)
	if err != nil || s.App == nil {
		return nil, err
	}
	return root.views(), nil
}

// groupViews returns the windows of the application's process group, the
// ones Stop asks to close; a process that left the group is signaled by
// no one, so its windows get no close request either.
func (s *session) groupViews(ctx context.Context) ([]node, error) {
	views, err := s.applicationViews(ctx)
	if err != nil || len(views) == 0 {
		return nil, err
	}
	members, err := linuxhost.GroupMembers(ctx, "/proc", s.App.PID())
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(views, func(v node) bool { return !slices.Contains(members, v.PID) }), nil
}

// applicationEnvironment is the session environment with the application's
// entries over it. Display routing cannot be overridden by them, and the
// application gets no sway IPC socket: only kago arranges the windows, as
// under the X11 driver, where the application cannot reach labwc.
func (s *session) applicationEnvironment(entries map[string]string) []string {
	env := process.Environment(s.Env, entries)
	return process.Environment(env, map[string]string{
		"WAYLAND_DISPLAY": s.Display, "XDG_RUNTIME_DIR": s.Runtime, "DISPLAY": "", "SWAYSOCK": "", "I3SOCK": "", "VK_ICD_FILENAMES": s.ICD,
		"GDK_BACKEND": "wayland", "QT_QPA_PLATFORM": "wayland", "SDL_VIDEODRIVER": "wayland",
		"ELECTRON_OZONE_PLATFORM_HINT": "wayland", "MOZ_ENABLE_WAYLAND": "1",
	})
}

// Exec runs a command with the application's environment in a process group
// of its own.
func (s *session) Exec(ctx context.Context, app driver.App) ([]byte, error) {
	return s.ExecWith(ctx, s.applicationEnvironment(app.Env), app)
}

// Launch starts the application and waits for its first window, which it
// moves to the output's origin and sizes to the output.
func (s *session) Launch(ctx context.Context, app driver.App) error {
	return s.bounded(ctx, func(timeout context.Context) error { return s.launch(ctx, timeout, app) })
}

func (s *session) launch(ctx, timeout context.Context, app driver.App) error {
	s.windows = windows{size: [2]int{s.Width, s.Height}, sized: map[int64]bool{}}
	if app.WindowTitle != "" {
		pattern, err := regexp.Compile(app.WindowTitle)
		if err != nil {
			return err
		}
		s.windows.title = pattern
	}
	if err := s.StartApp(ctx, s.applicationEnvironment(app.Env), app); err != nil {
		return err
	}
	if _, err := s.target(timeout); err != nil {
		return fmt.Errorf("window discovery: %w; window_title=%q; application output ends with %q", err, app.WindowTitle, s.AppLog.Tail())
	}
	// The first window gets the keyboard focus once; later operations
	// move the focus only to deliver keys.
	return s.ipc.command(timeout, fmt.Sprintf("[con_id=%d] focus", s.windows.subject))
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

// fit moves the client to the origin and confirms the requested size
// without changing focus or the output.
func (s *session) fit(ctx context.Context, id int64, want rect) error {
	command := fmt.Sprintf("[con_id=%d] floating enable, border none, resize set width %d px height %d px, move absolute position 0 0", id, want.Width, want.Height)
	if err := s.ipc.command(ctx, command); err != nil {
		if v, ok, viewErr := s.view(ctx, id); viewErr == nil && ok {
			got := v.client()
			return &gui.SizeError{Requested: [2]int{want.Width, want.Height}, Observed: [2]int{got.Width, got.Height}, Err: err}
		}
		return err
	}
	var got rect
	err := kit.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		v, ok, err := s.view(ctx, id)
		if err != nil || !ok {
			return false, err
		}
		got = v.client()
		return got == want, nil
	}, nil)
	if err != nil {
		return &gui.SizeError{Requested: [2]int{want.Width, want.Height}, Observed: [2]int{got.Width, got.Height}, Err: err}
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
func (s *session) SelectWindow(ctx context.Context, target gui.Window) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		s.windows.selected = 0
		active, err := kit.SelectsActive(target)
		if err != nil {
			return err
		}
		if !active {
			// The subject can stay hidden while another window is active;
			// every operation that needs it waits for it.
			_, _, err := s.locate(ctx)
			return err
		}
		var views []node
		return kit.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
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
			if linuxhost.Gone(s.App) {
				return false, kit.NoOtherWindow(s.App.Exit())
			}
			return false, nil
		}, func(err error) error {
			return fmt.Errorf("window: %s found no focused application window other than the subject %d (windows: %s): %w", gui.Active, s.windows.subject, describe(views), err)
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
// A subject kago has not sized yet is moved to the origin and given the
// current subject size first.
func (s *session) target(ctx context.Context) (rect, error) {
	var v node
	err := kit.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		found, ok, err := s.locate(ctx)
		if err != nil || ok {
			v = found
			return ok, err
		}
		if linuxhost.Gone(s.App) {
			return false, driver.Exited("application exited without a window", s.App.Exit())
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
	want := rect{Width: s.windows.size[0], Height: s.windows.size[1]}
	if err := s.fit(ctx, v.ID, want); err != nil {
		return rect{}, err
	}
	s.windows.sized[v.ID] = true
	return want, nil
}

// Stop asks the application's windows to close unless the engine asked
// the application to quit, waits for its process group, then signals it.
func (s *session) Stop(ctx context.Context, quit time.Duration) (driver.Exit, error) {
	return kit.Stop(ctx, s.App, quit, closeRequest, func() (int, error) { return s.closeWindows(ctx) })
}

// closeWindows sends the close request to the windows of the application's
// process group and returns how many accepted it. A window can close
// between the tree and its request; sway then reports no matching node, and
// the others still count.
func (s *session) closeWindows(ctx context.Context) (sent int, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		views, err := s.groupViews(ctx)
		if err != nil {
			return err
		}
		for _, v := range views {
			if s.ipc.command(ctx, fmt.Sprintf("[con_id=%d] kill", v.ID)) == nil {
				sent++
			}
		}
		return nil
	})
	return sent, err
}

// Resize fits the subject and waits for its client area to reach the requested size.
func (s *session) Resize(ctx context.Context, width, height int) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		if width > s.Width || height > s.Height {
			return fmt.Errorf("client %dx%d would extend beyond the %dx%d sway output", width, height, s.Width, s.Height)
		}
		s.windows.selected = 0
		return kit.Resize(&s.windows.size, &s.windows.sized, width, height, func() error {
			_, err := s.target(ctx)
			return err
		})
	})
}
