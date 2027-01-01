//go:build windows

package windows

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unsafe"

	win "golang.org/x/sys/windows"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/process"
)

// appWindow is a top-level window of a process in the job.
type appWindow struct {
	hwnd  win.HWND
	pid   uint32
	owner win.HWND
	title string
	class string
	// shown is true for a visible window that is not minimized.
	shown bool
	// client is the client area in screen coordinates.
	client image.Rectangle
}

// consoleClasses are the window classes of console hosts, which a console
// application in the job shows but which are not the application's windows.
var consoleClasses = []string{"ConsoleWindowClass", "PseudoConsoleWindow"}

// enumerated collects the windows EnumWindows reports; enumMu serializes its use.
var (
	enumMu     sync.Mutex
	enumerated []win.HWND
	enumerate  = sync.OnceValue(func() uintptr {
		return win.NewCallback(func(hwnd, _ uintptr) uintptr {
			enumerated = append(enumerated, win.HWND(hwnd))
			return 1
		})
	})
)

// topWindows returns every top-level window, the topmost first.
func topWindows() ([]win.HWND, error) {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumerated = enumerated[:0]
	if err := win.EnumWindows(enumerate(), nil); err != nil {
		return nil, fmt.Errorf("EnumWindows: %w", err)
	}
	return slices.Clone(enumerated), nil
}

// listWindows returns the top-level windows of the job's processes in z
// order, the topmost first, hidden ones included.
func (s *session) listWindows() ([]appWindow, error) {
	ids, err := s.job.processes()
	if err != nil {
		return nil, err
	}
	handles, err := topWindows()
	if err != nil {
		return nil, err
	}
	var windows []appWindow
	for _, h := range handles {
		var pid uint32
		if _, err := win.GetWindowThreadProcessId(h, &pid); err != nil || !inJob(ids, pid) {
			continue
		}
		class := className(h)
		if slices.Contains(consoleClasses, class) {
			continue
		}
		owner, iconic := value(procGetWindow, uintptr(h), ownerRelation), value(procIsIconic, uintptr(h))
		client, err := clientRect(h)
		if err != nil {
			// The window was destroyed after the enumeration.
			continue
		}
		windows = append(windows, appWindow{hwnd: h, pid: pid, owner: win.HWND(owner), title: windowText(h), class: class, shown: win.IsWindowVisible(h) && iconic == 0, client: client})
	}
	return windows, nil
}

// clientRect returns the client area of h in screen coordinates.
func clientRect(h win.HWND) (image.Rectangle, error) {
	var r win.Rect
	// #nosec G103 -- GetClientRect writes the RECT it is given.
	if err := check(procGetClientRect, uintptr(h), uintptr(unsafe.Pointer(&r))); err != nil {
		return image.Rectangle{}, err
	}
	var origin point
	// #nosec G103 -- ClientToScreen updates the POINT it is given.
	if err := check(procClientToScreen, uintptr(h), uintptr(unsafe.Pointer(&origin))); err != nil {
		return image.Rectangle{}, err
	}
	return image.Rect(int(origin.x), int(origin.y), int(origin.x+r.Right), int(origin.y+r.Bottom)), nil
}

// windowText reads the title Windows stores for h without sending the
// window a message, so a window whose thread is busy cannot hold it.
func windowText(h win.HWND) string {
	buf := make([]uint16, 512)
	// #nosec G103 -- InternalGetWindowText writes at most len(buf) characters.
	n := value(procInternalGetWindowText, uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return win.UTF16ToString(buf[:min(int(n), len(buf))])
}

func className(h win.HWND) string {
	buf := make([]uint16, 256)
	n, err := win.GetClassName(h, &buf[0], int32(len(buf))) // #nosec G115 -- The buffer holds 256 characters.
	if err != nil {
		return ""
	}
	return win.UTF16ToString(buf[:n])
}

// describe lists windows for a diagnostic.
func describe(windows []appWindow) string {
	parts := make([]string, 0, len(windows))
	for _, w := range windows {
		parts = append(parts, fmt.Sprintf("%#x %q class=%s pid=%d owner=%#x shown=%t client=%dx%d+%d+%d", w.hwnd, w.title, w.class, w.pid, w.owner, w.shown, w.client.Dx(), w.client.Dy(), w.client.Min.X, w.client.Min.Y))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// selection tracks which windows the session addresses.
type selection struct {
	// title filters the subject's title; nil accepts any.
	title *regexp.Regexp
	// subject is the scenario's window, 0 before discovery; subjectMark is
	// the window event number when it became the subject.
	subject     win.HWND
	subjectMark uint64
	// selected is the window a step selected with window: active, 0 for
	// the subject; selectedMark as subjectMark.
	selected     win.HWND
	selectedMark uint64
	// size is the current subject client size in logical pixels.
	size [2]int
	// sized records the subjects kago placed and sized.
	sized map[win.HWND]bool
	// captured is the window the last capture addressed.
	captured win.HWND
}

// nextSubject applies the identity rule of driver.Driver.SelectWindow, as
// the X11 driver does: a subject that exists keeps its identity, also while
// it is hidden. Only one that is gone is replaced, by the bottom-most shown
// window without an owner whose title matches; 0 when there is none.
func nextSubject(subject win.HWND, exists bool, windows []appWindow, title *regexp.Regexp) win.HWND {
	if subject != 0 && exists {
		return subject
	}
	for i := len(windows) - 1; i >= 0; i-- {
		w := windows[i]
		if w.shown && w.owner == 0 && (title == nil || title.MatchString(w.title)) {
			return w.hwnd
		}
	}
	return 0
}

// observe applies the identity rule to the listed windows. A window exists
// while it is listed and no destroy event came for it since it was chosen:
// a hide event leaves it in place, and a destroy event also covers a handle
// Windows reused. A selected window that is gone or hidden gives the step
// back to the subject.
func (s *session) observe(windows []appWindow) {
	exists := func(h win.HWND, mark uint64) bool {
		return h != 0 && slices.ContainsFunc(windows, func(w appWindow) bool { return w.hwnd == h }) && !s.monitor.destroyedSince(h, mark)
	}
	if next := nextSubject(s.sel.subject, exists(s.sel.subject, s.sel.subjectMark), windows, s.sel.title); next != s.sel.subject {
		s.sel.subject, s.sel.subjectMark = next, s.monitor.mark()
	}
	// A selected window that is gone or hidden, as a dialog an application
	// hides to close it, returns the step to the subject, as on macOS.
	// A listed, shown window can still be one whose handle Windows reused.
	shown := slices.ContainsFunc(windows, func(w appWindow) bool { return w.hwnd == s.sel.selected && w.shown })
	if s.sel.selected != 0 && (!shown || s.monitor.destroyedSince(s.sel.selected, s.sel.selectedMark)) {
		s.sel.selected = 0
	}
}

// addressed is the window the step addresses.
func (s *session) addressed() win.HWND {
	if s.sel.selected != 0 {
		return s.sel.selected
	}
	return s.sel.subject
}

// clientOrigin is where kago places the subject's client area on the screen.
var clientOrigin = image.Pt(40, 40)

// Exec runs a command with the application's environment in a job of its
// own, so ending the command leaves the application running. A process the
// command left behind keeps running, as on the other systems.
func (s *session) Exec(ctx context.Context, app driver.App) (output []byte, err error) {
	j, err := createJob()
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, j.close()) }()
	owned := j.owned()
	owned.Verbatim = app.Verbatim
	return process.RunWith(ctx, app.Dir, process.Environment(os.Environ(), app.Env), owned, app.Command, app.Args...)
}

// Launch starts the application in the job and waits for its first window,
// which it places at clientOrigin, sizes and brings to the foreground.
func (s *session) Launch(ctx context.Context, app driver.App) error {
	return s.bounded(ctx, func(timeout context.Context) error { return s.launch(ctx, timeout, app) })
}

func (s *session) launch(ctx, timeout context.Context, app driver.App) error {
	s.sel = selection{size: [2]int{s.width, s.height}, sized: map[win.HWND]bool{}}
	if app.WindowTitle != "" {
		pattern, err := regexp.Compile(app.WindowTitle)
		if err != nil {
			return err
		}
		s.sel.title = pattern
	}
	owned := s.job.owned()
	owned.Verbatim = app.Verbatim
	child, err := process.Start(ctx, app.Command, app.Args, process.Environment(os.Environ(), app.Env), app.Dir, s.appLog, owned)
	if err != nil {
		return err
	}
	s.app = child
	w, err := s.target(timeout)
	if err != nil {
		return fmt.Errorf("window discovery: %w; window_title=%q; application output ends with %q", err, app.WindowTitle, s.appLog.Tail())
	}
	return s.foreground(timeout, w.hwnd)
}

// target returns the window the step addresses once it is shown. It fails
// once the application exited, and under driver.WithoutWindowWait returns
// driver.ErrWindowUnavailable at once instead of waiting. A subject kago has
// not sized yet is placed and sized first.
func (s *session) target(ctx context.Context) (appWindow, error) {
	var found appWindow
	var windows []appWindow
	err := poll(ctx, func() (bool, error) {
		var err error
		if windows, err = s.listWindows(); err != nil {
			return false, err
		}
		s.observe(windows)
		id := s.addressed()
		for _, w := range windows {
			if id != 0 && w.hwnd == id && w.shown {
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
		return fmt.Errorf("waiting for the scenario subject or selected window (subject %#x, selected %#x, windows %s): %w", s.sel.subject, s.sel.selected, describe(windows), err)
	})
	if err != nil || found.hwnd != s.sel.subject || s.sel.sized[found.hwnd] {
		return found, err
	}
	client, err := s.fit(ctx, found.hwnd)
	if err != nil {
		// A window that never took kago's frame may not be the one the
		// application went on to show; name every window it had.
		if listed, lerr := s.listWindows(); lerr == nil {
			windows = listed
		}
		return found, fmt.Errorf("%w; windows %s", err, describe(windows))
	}
	s.sel.sized[found.hwnd] = true
	found.client = client
	return found, nil
}

// SelectWindow selects the subject or the foreground application window
// other than the subject for one step. It waits for the foreground window,
// not for the subject, which can stay hidden while another window is active.
func (s *session) SelectWindow(ctx context.Context, target gui.Window) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		s.sel.selected = 0
		windows, err := s.listWindows()
		if err != nil {
			return err
		}
		s.observe(windows)
		if active, err := kit.SelectsActive(target); err != nil || !active {
			return err
		}
		return poll(ctx, func() (bool, error) {
			if windows, err = s.listWindows(); err != nil {
				return false, err
			}
			s.observe(windows)
			foreground := win.GetForegroundWindow()
			for _, w := range windows {
				if w.hwnd == foreground && w.shown && foreground != s.sel.subject {
					s.sel.selected, s.sel.selectedMark = foreground, s.monitor.mark()
					return true, nil
				}
			}
			if !s.app.Running() {
				return false, kit.NoOtherWindow(s.app.Exit())
			}
			return false, nil
		}, func(err error) error {
			return fmt.Errorf("window: %s found no foreground application window other than the subject %#x (foreground %#x, windows %s): %w", gui.Active, s.sel.subject, win.GetForegroundWindow(), describe(windows), err)
		})
	})
}

// ActiveClient returns the foreground window when it belongs to the
// application, 0 otherwise.
func (s *session) ActiveClient() uint64 {
	foreground := win.GetForegroundWindow()
	var pid uint32
	if _, err := win.GetWindowThreadProcessId(foreground, &pid); err != nil {
		return 0
	}
	ids, err := s.job.processes()
	if err != nil || !inJob(ids, pid) {
		return 0
	}
	return uint64(foreground)
}

// foreground brings h to the foreground and waits until Windows reports it
// there. Windows refuses SetForegroundWindow to a process that did not get
// the last input while another program's window is in front, such as the
// runner's console window after the previous scenario ended. Each attempt
// therefore runs on the input thread attached to the thread of the current
// foreground window, which shares its input state and so may change it, and
// after the first refusal kago taps alt, which Windows also takes as leave
// to change the foreground. Alt goes to the window in front, so kago taps
// it only while that window is another program's: in an application window
// it can open the menu.
//
// A window disabled by its modal dialog cannot come to the foreground:
// Windows keeps the dialog in front. When the dialog, or another window the
// application owns through h, is the foreground window, h counts as there;
// input then reaches the dialog, as a person's would.
func (s *session) foreground(ctx context.Context, h win.HWND) error {
	attempts := 0
	var refused error
	inFront := func() bool { return win.GetForegroundWindow() == h || s.heldByModal(h) }
	return poll(ctx, func() (bool, error) {
		if inFront() {
			return true, nil
		}
		var err error
		if refused, err = s.raise(ctx, h, attempts > 0 && s.ActiveClient() == 0); err != nil {
			return false, err
		}
		attempts++
		return inFront(), nil
	}, func(err error) error {
		foreground := win.GetForegroundWindow()
		if refused != nil {
			err = errors.Join(err, fmt.Errorf("attaching to the thread of the foreground window: %w", refused))
		}
		return fmt.Errorf("window %#x did not come to the foreground; the foreground window is %#x %q: %w", h, foreground, windowText(foreground), err)
	})
}

// heldByModal reports whether h is disabled and the foreground window is
// an application window owned, directly or through other owned windows, by
// h: a modal dialog h waits on.
func (s *session) heldByModal(h win.HWND) bool {
	if value(procIsWindowEnabled, uintptr(h)) != 0 {
		return false
	}
	foreground := win.HWND(s.ActiveClient())
	return foreground != 0 && foreground != h && ownedBy(foreground, h, func(w win.HWND) win.HWND {
		return win.HWND(value(procGetWindow, uintptr(w), ownerRelation))
	})
}

// ownedBy reports whether owner, read through the owner function, leads
// from w to target. The owner chain is short; the bound only guards against
// a cycle.
func ownedBy(w, target win.HWND, owner func(win.HWND) win.HWND) bool {
	for depth := 0; w != 0 && depth < 32; depth++ {
		w = owner(w)
		if w == target {
			return true
		}
	}
	return false
}

// raise asks Windows to put h in front from the input thread, attached to
// the foreground window's thread, tapping alt first when tap is set. The
// attachment stays, as sender.attach describes: detaching here could reset
// the key state of an application thread with input left to read. Windows
// may grant the request without the attachment, so a failed attach is
// returned as refused, for the diagnostic, and not as an error.
func (s *session) raise(ctx context.Context, h win.HWND, tap bool) (refused, err error) {
	var attached error
	err = s.input.do(ctx, func() error {
		if tap {
			alt := namedKeys["alt"]
			if err := s.input.send([]input{press(alt), release(alt)}); err != nil {
				return err
			}
		}
		var pid uint32
		thread, err := win.GetWindowThreadProcessId(win.GetForegroundWindow(), &pid)
		if err == nil {
			attached = s.input.attach(thread)
		}
		value(procBringWindowToTop, uintptr(h))
		value(procSetForegroundWindow, uintptr(h))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return attached, nil
}

// Resize fits the subject and waits for its client area to reach the requested size.
func (s *session) Resize(ctx context.Context, width, height int) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		if err := s.checkDPI(); err != nil {
			return err
		}
		s.sel.selected = 0
		return kit.Resize(&s.sel.size, &s.sel.sized, width, height, func() error {
			_, err := s.target(ctx)
			return err
		})
	})
}
