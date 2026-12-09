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
	"strings"

	"github.com/nao1215/kago/internal/driver"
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
}

// rect is a rectangle as the bridge reports one, in screen points from the
// top left of the main display.
type rect struct {
	// X is the left edge.
	X int `json:"x"`
	// Y is the top edge.
	Y int `json:"y"`
	// W is the width.
	W int `json:"w"`
	// H is the height.
	H int `json:"h"`
}

// point is a pointer position as the bridge reports it, in screen points.
type point struct {
	// X is the horizontal position.
	X int `json:"x"`
	// Y is the vertical position.
	Y int `json:"y"`
}

// rectangle is r as an image.Rectangle.
func (r rect) rectangle() image.Rectangle { return image.Rect(r.X, r.Y, r.X+r.W, r.Y+r.H) }

// listedWindow is one window as the bridge lists it.
type listedWindow struct {
	rect
	// ID is the window number of the window server.
	ID uint32 `json:"id"`
	// PID is the process that owns the window.
	PID int `json:"pid"`
	// Title is the window's title, empty when the system withholds it.
	Title string `json:"title"`
	// Layer is the window level; normalLayer for document windows.
	Layer int `json:"layer"`
	// OnScreen reports a window the window server shows.
	OnScreen bool `json:"onscreen"`
	// Alpha is the window's opacity.
	Alpha float64 `json:"alpha"`
}

// listWindows returns the windows of the group's processes, the frontmost
// first, hidden ones included. A window's title bar inset is measured once,
// when it is first seen on screen.
func (s *session) listWindows(ctx context.Context) ([]appWindow, error) {
	pids, err := s.processes()
	if err != nil || len(pids) == 0 {
		return nil, err
	}
	var listed []listedWindow
	if err := s.bridge.call(ctx, "windows", map[string]any{"pids": pids}, &listed); err != nil {
		return nil, err
	}
	windows := make([]appWindow, 0, len(listed))
	for _, l := range listed {
		w := appWindow{id: l.ID, pid: l.PID, title: l.Title, layer: l.Layer, shown: l.OnScreen && l.Alpha > 0, frame: l.rectangle()}
		inset, err := s.inset(ctx, w)
		if err != nil {
			return nil, err
		}
		w.client = w.frame
		w.client.Min.Y = min(w.frame.Min.Y+inset, w.frame.Max.Y)
		windows = append(windows, w)
	}
	return windows, nil
}

// inset returns the title bar inset of w, measured once, when w is first
// seen on screen as a document window; 0 until then.
func (s *session) inset(ctx context.Context, w appWindow) (int, error) {
	s.insetsMu.Lock()
	defer s.insetsMu.Unlock()
	inset, known := s.insets[w.id]
	if known || !w.shown || w.layer != normalLayer {
		return inset, nil
	}
	inset, known, err := s.measureInset(ctx, w)
	if known {
		s.insets[w.id] = inset
	}
	return inset, err
}

// measureInset asks the bridge how far the content of w starts below its
// frame; known is false while the window is not accessible yet.
func (s *session) measureInset(ctx context.Context, w appWindow) (inset int, known bool, err error) {
	var reply struct {
		// Found reports that the window was accessible.
		Found bool `json:"found"`
		// Inset is the title bar height above the content.
		Inset int `json:"inset"`
	}
	err = s.bridge.call(ctx, "inset", map[string]any{"pid": w.pid, "x": w.frame.Min.X, "y": w.frame.Min.Y, "w": w.frame.Dx(), "h": w.frame.Dy()}, &reply)
	return reply.Inset, reply.Found, err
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
	// sized records the subjects kago placed and sized.
	sized map[uint32]bool
	// captured is the window the last capture addressed.
	captured uint32
}

// nextSubject applies the identity rule of driver.Driver.SelectWindow: a
// subject that exists keeps its identity, also while it is hidden. Only one
// that is gone is replaced, by the bottom-most shown document window whose
// title matches; 0 when there is none. macOS never reuses a window number
// within a session of the window server.
func nextSubject(subject uint32, windows []appWindow, title *regexp.Regexp) uint32 {
	if subject != 0 && slices.ContainsFunc(windows, func(w appWindow) bool { return w.id == subject }) {
		return subject
	}
	for i := len(windows) - 1; i >= 0; i-- {
		w := windows[i]
		if w.shown && w.layer == normalLayer && (title == nil || title.MatchString(w.title)) {
			return w.id
		}
	}
	return 0
}

// observe applies the identity rule to the listed windows. A selected
// window that is gone or no longer shown gives the step back to the
// subject: the window list keeps a closed window that its application
// still holds, off screen like a hidden one, so the two look alike.
func (s *session) observe(windows []appWindow) {
	s.sel.subject = nextSubject(s.sel.subject, windows, s.sel.title)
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

// Launch starts the application in its own process group and waits for its
// first window, which it places, sizes and brings to the front.
func (s *session) Launch(ctx context.Context, app driver.App) error {
	return s.bounded(ctx, func(timeout context.Context) error { return s.launch(ctx, timeout, app) })
}

func (s *session) launch(ctx, timeout context.Context, app driver.App) error {
	s.sel = selection{sized: map[uint32]bool{}}
	if app.WindowTitle != "" {
		pattern, err := regexp.Compile(app.WindowTitle)
		if err != nil {
			return err
		}
		s.sel.title = pattern
	}
	child, err := process.Start(ctx, app.Command, app.Args, environment(os.Environ(), app.Env), app.Dir, s.appLog, ownedProcess())
	if err != nil {
		return err
	}
	s.app = child
	s.group.Store(int64(child.PID()))
	w, err := s.target(timeout)
	if err != nil {
		return fmt.Errorf("window discovery: %w; window_title=%q; application output: %s", err, app.WindowTitle, s.appLog.String())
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
			if id != 0 && w.id == id && w.shown {
				found = w
				return true, nil
			}
		}
		if !s.app.Running() {
			return false, fmt.Errorf("application exited without a shown window: %w", s.app.Exit())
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
func (s *session) SelectWindow(ctx context.Context, target driver.Window) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		s.sel.selected = 0
		windows, err := s.listWindows(ctx)
		if err != nil {
			return err
		}
		s.observe(windows)
		switch target {
		case "", driver.Subject:
			return nil
		case driver.Active:
		default:
			return fmt.Errorf("unknown window selection %q", target)
		}
		return poll(ctx, func() (bool, error) {
			if windows, err = s.listWindows(ctx); err != nil {
				return false, err
			}
			s.observe(windows)
			active, err := s.active(ctx, windows)
			if err != nil {
				return false, err
			}
			if active != 0 && active != s.sel.subject {
				s.sel.selected = active
				return true, nil
			}
			if !s.app.Running() {
				return false, fmt.Errorf("window: %s: application exited without a window other than the subject: %w", driver.Active, s.app.Exit())
			}
			return false, nil
		}, func(err error) error {
			return fmt.Errorf("window: %s found no focused application window other than the subject %d (windows %s): %w", driver.Active, s.sel.subject, describe(windows), err)
		})
	})
}

// active returns the focused window of the frontmost application when that
// application is in the group and the window is listed and shown, 0
// otherwise.
func (s *session) active(ctx context.Context, windows []appWindow) (uint32, error) {
	var front int
	if err := s.bridge.call(ctx, "frontmost", nil, &front); err != nil {
		return 0, err
	}
	if !slices.ContainsFunc(windows, func(w appWindow) bool { return w.pid == front }) {
		return 0, nil
	}
	var frame *rect
	if err := s.bridge.call(ctx, "focused", map[string]any{"pid": front}, &frame); err != nil || frame == nil {
		return 0, err
	}
	want := frame.rectangle()
	for _, w := range windows {
		if w.pid == front && w.shown && w.frame == want {
			return w.id, nil
		}
	}
	return 0, nil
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
	active, err := s.active(ctx, windows)
	if err != nil {
		return 0
	}
	return uint64(active)
}

// foreground makes w's application frontmost with w focused and waits
// until the system reports it so. Only System Events may activate another
// application from a background process; the bridge then raises w.
func (s *session) foreground(ctx context.Context, w appWindow) error {
	asked := false
	return poll(ctx, func() (bool, error) {
		windows, err := s.listWindows(ctx)
		if err != nil {
			return false, err
		}
		if active, err := s.active(ctx, windows); err != nil || active == w.id {
			return err == nil, err
		}
		if asked {
			// Activation completes on the window server; ask again only
			// when it did not take for a while.
			asked = false
			return false, nil
		}
		asked = true
		var front int
		return false, s.bridge.call(ctx, "front", map[string]any{"pid": w.pid, "x": w.frame.Min.X, "y": w.frame.Min.Y, "w": w.frame.Dx(), "h": w.frame.Dy()}, &front)
	}, func(err error) error {
		var front int
		if failed := s.bridge.call(context.WithoutCancel(ctx), "frontmost", nil, &front); failed != nil {
			return fmt.Errorf("window %d of process %d did not come to the front: %w", w.id, w.pid, errors.Join(err, failed))
		}
		return fmt.Errorf("window %d of process %d did not come to the front; the frontmost process is %d: %w", w.id, w.pid, front, err)
	})
}
