//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/process"
)

// normalLayer is the window level of document windows and dialogs; menus,
// tooltips and panels float above it.
const normalLayer = 0

// appWindow is a window of a process in the application's group.
type appWindow struct {
	id    uint32
	pid   int
	title string
	layer int
	// shown is true for a window on screen that is not fully transparent.
	shown bool
	// frame is the window in screen points, title bar included.
	frame image.Rectangle
	// client is the part of frame below the title bar the system draws:
	// the whole frame for a window that hides its title and draws under a
	// transparent title bar, as gpui windows do.
	client image.Rectangle
	// measured is false for a shown document window whose title bar kago
	// could not measure yet, because the application does not list it to
	// accessibility yet: its client is not known.
	measured bool
}

// point is a pointer position in global points.
type point struct {
	// X is the horizontal position.
	X int
	// Y is the vertical position.
	Y int
}

// listed returns the windows of the group's processes, the frontmost
// first, hidden ones too unless onScreen, without their client areas. It
// gives up at ctx's deadline when the window server does not answer.
func (s *session) listed(ctx context.Context, onScreen bool) ([]appWindow, error) {
	pids, err := s.processes()
	if err != nil || len(pids) == 0 {
		return nil, err
	}
	return kit.Call(ctx, windowServer, func() []appWindow { return systemWindows(pids, onScreen) })
}

// listWindows returns the windows of the group's processes, the frontmost
// first, hidden ones included, with their client areas. A window's title
// bar inset is measured once, when it is first seen on screen.
func (s *session) listWindows(ctx context.Context) ([]appWindow, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	windows, err := s.listed(ctx, false)
	if err != nil {
		return nil, err
	}
	for i := range windows {
		w := &windows[i]
		inset, measured := s.inset(*w)
		w.client, w.measured = w.frame, measured
		w.client.Min.Y = min(w.frame.Min.Y+inset, w.frame.Max.Y)
	}
	return windows, nil
}

// inset returns the title bar inset of w, measured once, when w is first
// seen on screen as a document window, and whether it is measured: not
// while the application does not list w to accessibility yet. Other
// windows have none.
func (s *session) inset(w appWindow) (int, bool) {
	s.insetsMu.Lock()
	defer s.insetsMu.Unlock()
	inset, known := s.insets[w.id]
	if known || w.layer != normalLayer {
		return inset, true
	}
	if !w.shown {
		return 0, false
	}
	inset, known = axInset(w)
	if known {
		s.insets[w.id] = inset
	}
	return inset, known
}

// describe lists windows for a diagnostic.
func describe(windows []appWindow) string {
	parts := make([]string, 0, len(windows))
	for _, w := range windows {
		parts = append(parts, fmt.Sprintf("%d %q pid=%d layer=%d shown=%t frame=%dx%d+%d+%d client=%dx%d+%d+%d", w.id, w.title, w.pid, w.layer, w.shown, w.frame.Dx(), w.frame.Dy(), w.frame.Min.X, w.frame.Min.Y, w.client.Dx(), w.client.Dy(), w.client.Min.X, w.client.Min.Y))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// selection tracks which windows the session addresses.
type selection struct {
	// title filters the subject's title; nil accepts any.
	title *regexp.Regexp
	// subject is the scenario's window, 0 before discovery.
	subject uint32
	// selected is the window a step selected with window: active, 0 for the subject.
	selected uint32
	// size is the current subject client size in logical pixels.
	size [2]int
	// sized records the subjects kago placed and sized.
	sized map[uint32]bool
	// committed is whether kago sent the subject input: until then the
	// subject is the window kago found first, which a splash window gives
	// up by closing.
	committed bool
	// captured is the window the last capture addressed; the sampling
	// goroutine reads it too.
	captured atomic.Uint32
}

// nextSubject applies the identity rule of driver.Driver.SelectWindow: a
// subject that exists keeps its identity, also while it is hidden. One that
// is gone is replaced, by the bottom-most shown document window whose title
// matches; 0 when there is none. The window list keeps a window that its
// application closed but still holds, off screen like a hidden one, so
// before kago sent the subject input (committed), a subject off screen is
// replaced too when another window qualifies: a splash window closed in
// the process that then shows the main window. macOS never reuses a window
// number within a session of the window server.
func nextSubject(subject uint32, windows []appWindow, title *regexp.Regexp, committed bool) uint32 {
	at := slices.IndexFunc(windows, func(w appWindow) bool { return w.id == subject })
	if subject != 0 && at >= 0 && (committed || windows[at].shown) {
		return subject
	}
	for i := len(windows) - 1; i >= 0; i-- {
		w := windows[i]
		if w.shown && w.layer == normalLayer && (title == nil || title.MatchString(w.title)) {
			return w.id
		}
	}
	if subject != 0 && at >= 0 {
		return subject
	}
	return 0
}

// observe applies the identity rule to the listed windows. A selected
// window that is gone or no longer shown gives the step back to the
// subject: the window list keeps a closed window that its application
// still holds, off screen like a hidden one, so the two look alike.
func (s *session) observe(windows []appWindow) {
	if next := nextSubject(s.sel.subject, windows, s.sel.title, s.sel.committed); next != s.sel.subject {
		s.sel.subject, s.sel.committed = next, false
	}
	if s.sel.selected != 0 && !slices.ContainsFunc(windows, func(w appWindow) bool { return w.id == s.sel.selected && w.shown }) {
		s.sel.selected = 0
	}
}

// addressed is the window the step addresses.
func (s *session) addressed() uint32 {
	if s.sel.selected != 0 {
		return s.sel.selected
	}
	return s.sel.subject
}

// Exec runs a command with the application's environment in a process group
// of its own.
func (s *session) Exec(ctx context.Context, app driver.App) ([]byte, error) {
	return process.RunWith(ctx, app.Dir, process.Environment(os.Environ(), app.Env), ownedProcess(), app.Command, app.Args...)
}

// Launch starts the application in its own process group and waits for its
// first window, which it places, sizes and brings to the front.
func (s *session) Launch(ctx context.Context, app driver.App) error {
	return s.bounded(ctx, func(timeout context.Context) error { return s.launch(ctx, timeout, app) })
}

func (s *session) launch(ctx, timeout context.Context, app driver.App) error {
	s.sel = selection{size: [2]int{s.width, s.height}, sized: map[uint32]bool{}}
	if app.WindowTitle != "" {
		pattern, err := regexp.Compile(app.WindowTitle)
		if err != nil {
			return err
		}
		s.sel.title = pattern
	}
	child, err := process.Start(ctx, app.Command, app.Args, process.Environment(os.Environ(), app.Env), app.Dir, s.appLog, ownedProcess())
	if err != nil {
		return err
	}
	s.app = child
	s.group.Store(int64(child.PID()))
	w, err := s.target(timeout)
	if err != nil {
		return fmt.Errorf("window discovery: %w; window_title=%q; application output ends with %q", err, app.WindowTitle, s.appLog.Tail())
	}
	return s.foreground(timeout, w)
}

// target returns the window the step addresses once it is shown. It fails
// once the application exited, and under driver.WithoutWindowWait returns
// driver.ErrWindowUnavailable at once instead of waiting. A subject kago has
// not sized yet is placed and sized first; one that leaves the screen
// meanwhile is looked for again.
func (s *session) target(ctx context.Context) (appWindow, error) {
	for {
		w, err := s.shownTarget(ctx)
		if !errors.Is(err, errLeftScreen) {
			return w, err
		}
	}
}

// shownTarget is one search of target.
func (s *session) shownTarget(ctx context.Context) (appWindow, error) {
	var found appWindow
	var windows []appWindow
	err := poll(ctx, func() (bool, error) {
		var err error
		if windows, err = s.listWindows(ctx); err != nil {
			return false, err
		}
		s.observe(windows)
		id := s.addressed()
		for _, w := range windows {
			// A client kago cannot measure yet would size and capture the wrong area.
			if id != 0 && w.id == id && w.shown && w.measured {
				found = w
				return true, nil
			}
		}
		if !s.app.Running() {
			return false, driver.Exited("application exited without a shown window", s.app.Exit())
		}
		if !driver.WaitsForWindow(ctx) {
			return false, driver.ErrWindowUnavailable
		}
		return false, nil
	}, func(err error) error {
		return fmt.Errorf("waiting for the scenario subject or selected window (subject %d, selected %d, windows %s): %w", s.sel.subject, s.sel.selected, describe(windows), err)
	})
	if err != nil || found.id != s.sel.subject || s.sel.sized[found.id] {
		return found, err
	}
	sized, err := s.fit(ctx, found)
	if err != nil {
		return found, err
	}
	s.sel.sized[found.id] = true
	return sized, nil
}

// SelectWindow selects the subject or the focused window of the frontmost
// application, when it is the application's and not the subject, for one
// step. It waits for that window, not for the subject.
func (s *session) SelectWindow(ctx context.Context, target gui.Window) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		s.sel.selected = 0
		windows, err := s.listWindows(ctx)
		if err != nil {
			return err
		}
		s.observe(windows)
		if active, err := kit.SelectsActive(target); err != nil || !active {
			return err
		}
		return poll(ctx, func() (bool, error) {
			if windows, err = s.listWindows(ctx); err != nil {
				return false, err
			}
			s.observe(windows)
			if active := s.active(windows); active != 0 && active != s.sel.subject {
				s.sel.selected = active
				return true, nil
			}
			if !s.app.Running() {
				return false, kit.NoOtherWindow(s.app.Exit())
			}
			return false, nil
		}, func(err error) error {
			return fmt.Errorf("window: %s found no focused application window other than the subject %d (windows %s): %w", gui.Active, s.sel.subject, describe(windows), err)
		})
	})
}

// active returns the focused window of the frontmost application when that
// application is in the group and the window is listed and shown, 0
// otherwise.
func (s *session) active(windows []appWindow) uint32 {
	front := axFrontmost()
	if !slices.ContainsFunc(windows, func(w appWindow) bool { return w.pid == front }) {
		return 0
	}
	number, frame, ok := axFocused(front)
	if !ok {
		return 0
	}
	want := rectangleOf(frame)
	for _, w := range windows {
		if w.pid == front && w.shown && (w.id == number || number == 0 && w.frame == want) {
			return w.id
		}
	}
	return 0
}

// ActiveClient returns the focused window of the frontmost application when
// it is the application's, 0 otherwise.
func (s *session) ActiveClient() uint64 {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	windows, err := s.listWindows(ctx)
	if err != nil {
		return 0
	}
	return uint64(s.active(windows))
}

// foreground makes w's application frontmost with w focused and waits
// until the system reports it so. Only System Events may activate another
// application from a background process; the accessibility API then
// raises w.
func (s *session) foreground(ctx context.Context, w appWindow) error {
	asked := false
	return poll(ctx, func() (bool, error) {
		windows, err := s.listWindows(ctx)
		if err != nil {
			return false, err
		}
		if s.active(windows) == w.id {
			return true, nil
		}
		if asked {
			// Activation completes on the window server; ask again only
			// when it did not take for a while.
			asked = false
			return false, nil
		}
		asked = true
		if err := activate(ctx, s.dir, w.pid); err != nil {
			return false, err
		}
		// A busy application raises its window once it answers; the
		// activation above is asked again meanwhile.
		if err := axRaise(w); err != nil && !errors.Is(err, errAppBusy) {
			return false, err
		}
		return false, nil
	}, func(err error) error {
		return fmt.Errorf("window %d of process %d did not come to the front; the frontmost process is %d: %w", w.id, w.pid, axFrontmost(), err)
	})
}

// osascript runs AppleScript. It ships with macOS, and the system grants
// the automation permission a GitHub runner has to it as it does to the
// shell.
const osascript = "/usr/bin/osascript"

// systemEventsTimeout bounds one System Events request: it answers within
// a second, unless it holds a request to a process that is exiting, for
// minutes.
const systemEventsTimeout = 5 * time.Second

// askSystemEvents runs one AppleScript statement for System Events in an
// osascript process of its own, which systemEventsTimeout ends.
func askSystemEvents(ctx context.Context, dir, statement string) error {
	ctx, cancel := context.WithTimeout(ctx, systemEventsTimeout)
	defer cancel()
	out, err := process.Run(ctx, dir, nil, osascript, "-e", `tell application "System Events" to `+statement)
	if err != nil {
		return fmt.Errorf("asking System Events to %s: %w: %s", statement, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// activate makes process pid the frontmost application.
func activate(ctx context.Context, dir string, pid int) error {
	return askSystemEvents(ctx, dir, "set frontmost of (first process whose unix id is "+strconv.Itoa(pid)+") to true")
}

// Resize fits the subject and waits for its client area to reach the requested size.
func (s *session) Resize(ctx context.Context, width, height int) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		s.sel.selected = 0
		return kit.Resize(&s.sel.size, &s.sel.sized, width, height, func() error {
			_, err := s.target(ctx)
			return err
		})
	})
}
