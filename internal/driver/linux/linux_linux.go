//go:build linux

// Package linux runs applications on private headless XWayland displays.
package linux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/composite"
	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linuxhost"
	"github.com/nao1215/kago/internal/process"
)

// Platform names the baseline namespace of approved images this driver captures.
const Platform = "linux-x11"

// The session implements the driver contract and its optional debug state.
var (
	_ driver.Driver    = (*session)(nil)
	_ driver.Inspector = (*session)(nil)
)

type session struct {
	// Recording reports the driver's own events to the flight recording.
	driver.Recording
	// Host holds the display's runtime, size, outputs and owned processes.
	linuxhost.Host
	icd  string
	conn *xgb.Conn
	root xproto.Window
	// owner is kago's own window; see decorate.
	owner xproto.Window
	// wayland names the compositor's Wayland socket in Runtime.
	wayland string
	// bridge is the compositor's window that owns CLIPBOARD for a Wayland
	// selection, 0 until the first one.
	bridge xproto.Window
	// ending holds the socket under conn and whether the session ended.
	ending ending
	// atoms caches the atoms interned on the display.
	atoms atomTable
	// loop holds what the event goroutine shares with step operations.
	loop eventLoop
	// keyboard holds the keymap kago read and the keycodes it remapped.
	keyboard keyboard
	// lastInput records where the last input went.
	lastInput lastInput
	// captures counts the frames Capture read and the time it took.
	captures captureStats
	// sel tracks which windows the session addresses.
	sel selection
	// windows holds the per-window lifetime state of step operations.
	windows windowSets
}

// New starts an isolated compositor and XWayland server.
func New(ctx context.Context, width, height int) (driver.Driver, error) {
	if err := driver.CheckSize(width, height); err != nil {
		return nil, err
	}
	icd, err := linuxhost.SoftwareVulkan()
	if err != nil {
		return nil, err
	}
	if err := checkDependencies(process.CheckExecutable, icd); err != nil {
		return nil, err
	}
	dir, err := linuxhost.NewRuntime()
	if err != nil {
		return nil, err
	}
	s := &session{Host: linuxhost.Host{Runtime: dir, Width: width, Height: height, Timeout: driver.OperationTimeout(ctx), Log: process.NewLog(), AppLog: process.NewLog()}, icd: icd, atoms: atomTable{names: map[string]xproto.Atom{}}, windows: windowSets{watched: map[xproto.Window]bool{}, tracked: map[xproto.Window]bool{}}, loop: eventLoop{changes: make(chan struct{}, 1)}}
	if err := s.start(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}
func (s *session) start(ctx context.Context) error {
	config := filepath.Join(s.Runtime, "config")
	if err := os.MkdirAll(config, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(config, "rc.xml"), []byte(compositorConfig), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(config, "autostart"), nil, 0600); err != nil {
		return err
	}
	s.Env = linuxhost.CompositorEnvironment(s.Runtime, nil)
	child, err := process.Start(ctx, "labwc", []string{"-d", "-C", config}, s.Env, "", s.Log, linuxhost.OwnedProcess())
	if err != nil {
		return err
	}
	s.Compositor = child
	return s.bounded(ctx, s.connect)
}

// connect waits for the display the compositor started and prepares it.
func (s *session) connect(timeout context.Context) error {
	display, wayland, err := s.waitDisplay(timeout)
	if err != nil {
		return err
	}
	s.Display, s.wayland = display, wayland
	s.Env = process.Environment(s.Env, map[string]string{"DISPLAY": display, "WAYLAND_DISPLAY": wayland})
	output, err := process.Run(timeout, "", s.Env, "wlr-randr", "--output", "HEADLESS-1", "--custom-mode", fmt.Sprintf("%dx%d", s.Width, s.Height), "--scale", "1")
	if err != nil {
		return fmt.Errorf("output size: %w: %s", err, output)
	}
	conn, socket, err := connectDisplay(timeout, display)
	if err != nil {
		return err
	}
	s.conn = conn
	if err := s.adopt(socket); err != nil {
		return err
	}
	s.root = xproto.Setup(s.conn).DefaultScreen(s.conn).Root
	if _, err := composite.QueryVersion(s.conn, 0, 4).Reply(); err != nil {
		return err
	}
	if err := composite.RedirectSubwindowsChecked(s.conn, s.root, composite.RedirectAutomatic).Check(); err != nil {
		return err
	}
	if _, err := damage.QueryVersion(s.conn, 1, 1).Reply(); err != nil {
		return err
	}
	if _, err := xtest.GetVersion(s.conn, 2, 2).Reply(); err != nil {
		return err
	}
	if err := s.waitWindowManager(timeout); err != nil {
		return err
	}
	// Initialize XTEST's EI fallback before launch; XWayland can discard the first event.
	// Reusing the current position leaves the pointer in place and sends no app input.
	position, err := xproto.QueryPointer(s.conn, s.root).Reply()
	if err != nil {
		return err
	}
	if err := xtest.FakeInputChecked(s.conn, xproto.MotionNotify, 0, 0, s.root, position.RootX, position.RootY, 0).Check(); err != nil {
		return err
	}
	if err := s.park(timeout); err != nil {
		return err
	}
	if err := s.decorate(); err != nil {
		return err
	}
	// Toolkits answer _NET_WM_PING on the root with SubstructureNotify (GTK,
	// Tk) or StructureNotify (Qt 6); kago selects both to receive either.
	if err := xproto.ChangeWindowAttributesChecked(s.conn, s.root, xproto.CwEventMask, []uint32{xproto.EventMaskStructureNotify | xproto.EventMaskSubstructureNotify | xproto.EventMaskPropertyChange}).Check(); err != nil {
		return err
	}
	// The event goroutine reads these atoms; intern them before it starts.
	if s.atoms.wmProtocols, err = s.atom("WM_PROTOCOLS"); err != nil {
		return err
	}
	if s.atoms.netWmPing, err = s.atom("_NET_WM_PING"); err != nil {
		return err
	}
	if s.atoms.sync, err = s.atom("_KAGO_SYNC"); err != nil {
		return err
	}
	s.loop.done = make(chan struct{})
	go s.events()
	return nil
}

// park moves the pointer to the bottom-right corner of the display before
// the application starts. The X server starts it at the centre, where an
// application then shows a hover nobody asked for until it repaints after
// the first pointer input; gpui kept such a hover through kago's first moves.
func (s *session) park(ctx context.Context) error {
	// #nosec G115 -- CheckSize bounds the display size far inside int16.
	x, y := int16(s.Width-1), int16(s.Height-1)
	if err := xproto.WarpPointerChecked(s.conn, 0, s.root, 0, 0, 0, 0, x, y).Check(); err != nil {
		return err
	}
	return awaitPointer(ctx, x, y, func() (*xproto.QueryPointerReply, error) { return xproto.QueryPointer(s.conn, s.root).Reply() })
}

// atom interns name once per display; atoms never change for a server's lifetime.
func (s *session) atom(name string) (xproto.Atom, error) {
	if atom, ok := s.atoms.names[name]; ok {
		return atom, nil
	}
	// #nosec G115 -- Atom names are fixed constants and process IDs are positive OS identifiers.
	r, err := xproto.InternAtom(s.conn, false, uint16(len(name)), name).Reply()
	if err != nil {
		return 0, err
	}
	s.atoms.names[name] = r.Atom
	return r.Atom, nil
}

// property reads up to words 32-bit units of the named property of window;
// kind GetPropertyTypeAny accepts any type.
func (s *session) property(window xproto.Window, name string, kind xproto.Atom, words uint32) (*xproto.GetPropertyReply, error) {
	atom, err := s.atom(name)
	if err != nil {
		return nil, err
	}
	return xproto.GetProperty(s.conn, false, window, atom, kind, 0, words).Reply()
}

// card32s decodes a format-32 property value; a trailing partial unit is ignored.
func card32s(value []byte) []uint32 {
	out := make([]uint32, 0, len(value)/4)
	for offset := 0; offset+4 <= len(value); offset += 4 {
		out = append(out, xgb.Get32(value[offset:]))
	}
	return out
}

// fake sends one XTEST key or button event of the given kind to the root window.
func (s *session) fake(kind, detail byte, delay uint32) error {
	return xtest.FakeInputChecked(s.conn, kind, detail, delay, s.root, 0, 0, 0).Check()
}

// decorate creates kago's own window, which owns the compositing manager
// selections and receives the client messages kago sends itself, and
// advertises _GTK_FRAME_EXTENTS.
func (s *session) decorate() error {
	owner, err := xproto.NewWindowId(s.conn)
	if err != nil {
		return err
	}
	if err := xproto.CreateWindowChecked(s.conn, 0, owner, s.root, 0, 0, 1, 1, 0, xproto.WindowClassInputOutput, 0, 0, nil).Check(); err != nil {
		return err
	}
	s.owner = owner
	for _, name := range []string{fmt.Sprintf("_NET_WM_CM_S%d", s.root), "_NET_WM_CM_S0"} {
		atom, err := s.atom(name)
		if err != nil {
			return err
		}
		if err := xproto.SetSelectionOwnerChecked(s.conn, owner, atom, xproto.TimeCurrentTime).Check(); err != nil {
			return err
		}
	}
	supported, err := s.atom("_NET_SUPPORTED")
	if err != nil {
		return err
	}
	extents, err := s.atom("_GTK_FRAME_EXTENTS")
	if err != nil {
		return err
	}
	data := make([]byte, 4)
	xgb.Put32(data, uint32(extents))
	return xproto.ChangePropertyChecked(s.conn, xproto.PropModeAppend, s.root, supported, xproto.AtomAtom, 32, 1, data).Check()
}

// applicationEnvironment is the session environment with the application's
// entries over it; display routing cannot be overridden by them.
func (s *session) applicationEnvironment(entries map[string]string) []string {
	env := process.Environment(s.Env, entries)
	return process.Environment(env, map[string]string{"DISPLAY": s.Display, "WAYLAND_DISPLAY": "", "XDG_RUNTIME_DIR": s.Runtime, "VK_ICD_FILENAMES": s.icd, "GDK_BACKEND": "x11", "QT_QPA_PLATFORM": "xcb"})
}

// Exec runs a command with the application's environment in a process group
// of its own.
func (s *session) Exec(ctx context.Context, app driver.App) ([]byte, error) {
	return process.RunWith(ctx, app.Dir, s.applicationEnvironment(app.Env), linuxhost.OwnedProcess(), app.Command, app.Args...)
}

// Launch discovers new client windows on the exclusively owned display.
func (s *session) Launch(ctx context.Context, app driver.App) error {
	return s.bounded(ctx, func(timeout context.Context) error { return s.launch(ctx, timeout, app) })
}

// launch starts the application, which lives as long as ctx, and waits
// within timeout for its client window.
func (s *session) launch(ctx, timeout context.Context, app driver.App) error {
	pattern, err := regexp.Compile(app.WindowTitle)
	if err != nil {
		return err
	}
	if app.WindowTitle != "" {
		s.sel.title = pattern
	}
	s.windows.preexisting = map[xproto.Window]bool{}
	if err := s.excludeExisting(s.root); err != nil {
		return err
	}
	s.sel.sized = map[xproto.Window]bool{}
	s.windows.remapped = map[xproto.Window]bool{}
	s.windows.abandoned = map[xproto.Window]bool{}
	child, err := process.Start(ctx, app.Command, app.Args, s.applicationEnvironment(app.Env), app.Dir, s.AppLog, linuxhost.OwnedProcess())
	if err != nil {
		return err
	}
	s.App = child
	if err := s.refreshTarget(timeout); err != nil {
		pattern := ""
		if s.sel.title != nil {
			pattern = s.sel.title.String()
		}
		return fmt.Errorf("window discovery: %w; subject=%d window_title=%q windows=%s; application output ends with %q", err, s.sel.subject, pattern, s.describeClients(), s.AppLog.Tail())
	}
	return nil
}

// closeRequest is the X11 client message that asks a window to close.
const closeRequest = "WM_DELETE_WINDOW"

// Stop sends closeRequest to the application's windows unless the engine
// asked it to quit, then stops it as driver.Stop does.
func (s *session) Stop(ctx context.Context, quit time.Duration) (driver.Exit, error) {
	return driver.Stop(ctx, s.App, quit, closeRequest, func() (sent int, err error) {
		err = s.bounded(ctx, func(context.Context) error {
			var err error
			sent, err = s.closeWindows()
			return err
		})
		return sent, err
	})
}

// Changes reports XDamage notifications for the application window.
func (s *session) Changes() <-chan struct{} { return s.loop.changes }

// Close stops owned children and releases the display connection.
func (s *session) Close() error {
	return s.Shutdown(func() []error {
		// Closing the socket, not conn, takes no round trip, so a server that
		// does not answer cannot hold teardown; stopping the compositor's
		// group ends Xwayland.
		s.end()
		s.ending.mu.Lock()
		endErr := s.ending.err
		s.ending.mu.Unlock()
		return []error{endErr, s.awaitEvents()}
	})
}

// Inspect reports client geometry, pointer routing, focus and damage count.
// It only queries the display: it never waits for, selects or resizes a client,
// and a vanished window is reported rather than awaited.
func (s *session) Inspect(ctx context.Context) (state map[string]any, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		state, err = s.inspect(ctx)
		return err
	})
	return s.Describe(ctx, state), err
}

func (s *session) inspect(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	focus, err := xproto.GetInputFocus(s.conn).Reply()
	if err != nil {
		return nil, err
	}
	state := map[string]any{"application_log": s.AppLog.String(), "capture_rule": "pinned subject with overlapping clients; explicit selection is step-local", "subject_window": uint32(s.sel.subject), "captured_window": uint32(s.sel.captured), "captured_window_title": s.windowTitle(s.sel.captured), "runtime_directory": s.Runtime, "window": uint32(s.sel.window), "root": uint32(s.root), "size": []int{s.Width, s.Height}, "input_focus": uint32(focus.Focus), "active_window": uint32(s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW")), "damage_events": s.loop.damageEvents.Load(), "capture_count": s.captures.count.Load(), "capture_duration_ns": s.captures.nanos.Load(), "remapped_windows": windowIDs(s.windows.remapped), "abandoned_windows": windowIDs(s.windows.abandoned), "application_windows": s.describeClients()}
	exists, _, err := s.windowState(s.sel.window)
	if err != nil || !exists {
		state["window_exists"] = false
		return state, err
	}
	state["window_exists"] = true
	state["window_title"] = s.windowTitle(s.sel.window)
	geometry, err := xproto.GetGeometry(s.conn, xproto.Drawable(s.sel.window)).Reply()
	if err != nil {
		return state, ignoreVanished(err)
	}
	state["client_size"] = []uint16{geometry.Width, geometry.Height}
	origin, err := xproto.TranslateCoordinates(s.conn, s.sel.window, s.root, 0, 0).Reply()
	if err != nil {
		return state, ignoreVanished(err)
	}
	state["origin"] = []int16{origin.DstX, origin.DstY}
	pointer, err := xproto.QueryPointer(s.conn, s.sel.window).Reply()
	if err != nil {
		return state, ignoreVanished(err)
	}
	state["pointer_root"] = []int16{pointer.RootX, pointer.RootY}
	state["pointer_client"] = []int16{pointer.WinX, pointer.WinY}
	return state, nil
}

// windowIDs returns the windows in set in ascending order.
func windowIDs(set map[xproto.Window]bool) []uint32 {
	ids := make([]uint32, 0, len(set))
	for window := range set {
		ids = append(ids, uint32(window))
	}
	slices.Sort(ids)
	return ids
}

// ignoreVanished drops errors caused by a window destroyed between two requests.
func ignoreVanished(err error) error {
	if vanishedWindow(err) {
		return nil
	}
	return err
}
