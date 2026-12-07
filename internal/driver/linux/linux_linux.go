//go:build linux

// Package linux runs applications on private headless XWayland displays.
package linux

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/composite"
	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
	"golang.org/x/sys/unix"
)

// Platform names the baseline namespace of approved images this driver captures.
const Platform = "linux-x11"

// The engine reaches optional driver features through these interfaces.
var (
	_ driver.WindowSelector = (*session)(nil)
	_ driver.Inspector      = (*session)(nil)
	_ driver.InputFence     = (*session)(nil)
	_ driver.Stopper        = (*session)(nil)
)

type session struct {
	captureCount     atomic.Uint64
	captureNanos     atomic.Int64
	appLog           *process.Log
	preexisting      map[xproto.Window]bool
	configured       map[xproto.Window]bool
	remapped         map[xproto.Window]bool
	abandoned        map[xproto.Window]bool
	unicode          keyPool
	wmProtocols      xproto.Atom
	netWmPing        xproto.Atom
	pingSerial       uint32
	pongs            chan uint32
	watched          map[xproto.Window]bool
	damageEvents     atomic.Uint64
	keymapEpoch      atomic.Uint64
	keymapGeneration uint64
	unicodeEpoch     uint64
	keymap           *xproto.GetKeyboardMappingReply
	icd              string
	runtime          string
	env              []string
	compositor       *process.Child
	app              *process.Child
	conn             *xgb.Conn
	// socket carries conn; end closes it. endMu guards it, ended and endErr,
	// which the watchdog of bounded writes.
	socket         net.Conn
	endMu          sync.Mutex
	ended          bool
	endErr         error
	timeout        time.Duration
	root           xproto.Window
	display        string
	window         xproto.Window
	subject        xproto.Window
	titlePattern   *regexp.Regexp
	explicitWindow bool
	capturedWindow xproto.Window
	atoms          map[string]xproto.Atom
	changes        chan struct{}
	eventsDone     chan struct{}
	log            *process.Log
	width, height  int
	repaintMu      sync.Mutex
	repaintErr     error
	closeOnce      sync.Once
	closeErr       error
}

// New starts an isolated compositor and XWayland server.
func New(ctx context.Context, width, height int) (driver.Driver, error) {
	if err := driver.CheckSize(width, height); err != nil {
		return nil, err
	}
	paths, err := filepath.Glob("/usr/share/vulkan/icd.d/lvp_icd*.json")
	if err != nil {
		return nil, err
	}
	if err := checkDependencies(process.CheckExecutable, paths); err != nil {
		return nil, err
	}
	dir, err := socketDirectory([]string{os.TempDir(), os.Getenv("XDG_RUNTIME_DIR"), "/tmp"})
	if err != nil {
		return nil, err
	}
	s := &session{timeout: driver.OperationTimeout(ctx), icd: paths[0], atoms: map[string]xproto.Atom{}, watched: map[xproto.Window]bool{}, runtime: dir, width: width, height: height, changes: make(chan struct{}, 1), pongs: make(chan uint32, 4), log: process.NewLog(), appLog: process.NewLog()}
	if err := s.start(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}
func (s *session) start(ctx context.Context) error {
	config := filepath.Join(s.runtime, "config")
	if err := os.MkdirAll(config, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(config, "rc.xml"), []byte(compositorConfig), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(config, "autostart"), nil, 0600); err != nil {
		return err
	}
	s.env = environment(os.Environ(), map[string]string{"XDG_RUNTIME_DIR": s.runtime, "WLR_BACKENDS": "headless", "WLR_RENDERER": "pixman", "WLR_HEADLESS_OUTPUTS": "1", "WAYLAND_DISPLAY": "", "DISPLAY": "", "XKB_DEFAULT_LAYOUT": "us", "XKB_DEFAULT_VARIANT": ""})
	child, err := process.Start(ctx, "labwc", []string{"-d", "-C", config}, s.env, "", s.log, ownedProcess())
	if err != nil {
		return err
	}
	s.compositor = child
	return s.bounded(ctx, s.connect)
}

// connect waits for the display the compositor started and prepares it.
func (s *session) connect(timeout context.Context) error {
	display, wayland, err := s.waitDisplay(timeout)
	if err != nil {
		return err
	}
	s.display = display
	s.env = environment(s.env, map[string]string{"DISPLAY": display, "WAYLAND_DISPLAY": wayland})
	output, err := process.Run(timeout, "", s.env, "wlr-randr", "--output", "HEADLESS-1", "--custom-mode", fmt.Sprintf("%dx%d", s.width, s.height), "--scale", "1")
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
	if err := s.decorate(); err != nil {
		return err
	}
	// Toolkits answer _NET_WM_PING on the root with SubstructureNotify (GTK,
	// Tk) or StructureNotify (Qt 6); kago selects both to receive either.
	if err := xproto.ChangeWindowAttributesChecked(s.conn, s.root, xproto.CwEventMask, []uint32{xproto.EventMaskStructureNotify | xproto.EventMaskSubstructureNotify | xproto.EventMaskPropertyChange}).Check(); err != nil {
		return err
	}
	// The event goroutine reads these atoms; intern them before it starts.
	if s.wmProtocols, err = s.atom("WM_PROTOCOLS"); err != nil {
		return err
	}
	if s.netWmPing, err = s.atom("_NET_WM_PING"); err != nil {
		return err
	}
	s.eventsDone = make(chan struct{})
	go s.events()
	return nil
}

// atom interns name once per display; atoms never change for a server's lifetime.
func (s *session) atom(name string) (xproto.Atom, error) {
	if atom, ok := s.atoms[name]; ok {
		return atom, nil
	}
	// #nosec G115 -- Atom names are fixed constants and process IDs are positive OS identifiers.
	r, err := xproto.InternAtom(s.conn, false, uint16(len(name)), name).Reply()
	if err != nil {
		return 0, err
	}
	s.atoms[name] = r.Atom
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

func (s *session) decorate() error {
	owner, err := xproto.NewWindowId(s.conn)
	if err != nil {
		return err
	}
	if err := xproto.CreateWindowChecked(s.conn, 0, owner, s.root, 0, 0, 1, 1, 0, xproto.WindowClassInputOutput, 0, 0, nil).Check(); err != nil {
		return err
	}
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
func (s *session) events() {
	defer close(s.eventsDone)
	defer close(s.changes)
	borders := map[xproto.Window]uint16{}
	for {
		event, err := s.conn.WaitForEvent()
		if err != nil || event == nil {
			return
		}
		if _, ok := event.(xproto.MappingNotifyEvent); ok {
			s.keymapEpoch.Add(1)
		}
		if message, ok := event.(xproto.ClientMessageEvent); ok {
			s.pong(message)
			continue
		}
		switch e := event.(type) {
		case xproto.CreateNotifyEvent:
			if e.Parent == s.root {
				borders[e.Window] = e.BorderWidth
			}
			continue
		case xproto.ConfigureNotifyEvent:
			if e.Event == s.root && borderChanged(borders, e.Window, e.BorderWidth) {
				go s.recordRepaint(e.Window)
			}
		case xproto.DestroyNotifyEvent:
			delete(borders, e.Window)
		case damage.NotifyEvent:
			s.damageEvents.Add(1)
		case xproto.MapNotifyEvent, xproto.UnmapNotifyEvent, xproto.PropertyNotifyEvent:
		default:
			continue
		}
		select {
		case s.changes <- struct{}{}:
		default:
		}
	}
}

// pong forwards a client's _NET_WM_PING reply to a waiting ping.
func (s *session) pong(message xproto.ClientMessageEvent) {
	if message.Type != s.wmProtocols || message.Format != 32 || xproto.Atom(message.Data.Data32[0]) != s.netWmPing {
		return
	}
	select {
	case s.pongs <- message.Data.Data32[1]:
	default:
	}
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
		s.titlePattern = pattern
	}
	env := environment(s.env, app.Env)
	// Display routing cannot be overridden by application environment entries.
	env = environment(env, map[string]string{"DISPLAY": s.display, "WAYLAND_DISPLAY": "", "XDG_RUNTIME_DIR": s.runtime, "VK_ICD_FILENAMES": s.icd, "GDK_BACKEND": "x11", "QT_QPA_PLATFORM": "xcb"})
	s.preexisting = map[xproto.Window]bool{}
	if err := s.excludeExisting(s.root); err != nil {
		return err
	}
	s.configured = map[xproto.Window]bool{}
	s.remapped = map[xproto.Window]bool{}
	s.abandoned = map[xproto.Window]bool{}
	child, err := process.Start(ctx, app.Command, app.Args, env, app.Dir, s.appLog, ownedProcess())
	if err != nil {
		return err
	}
	s.app = child
	if err := s.refreshTarget(timeout); err != nil {
		pattern := ""
		if s.titlePattern != nil {
			pattern = s.titlePattern.String()
		}
		return fmt.Errorf("window discovery: %w; subject=%d window_title=%q windows=%s; application output: %s", err, s.subject, pattern, s.describeClients(), s.appLog.String())
	}
	return nil
}

// closeRequest is the X11 client message that asks a window to close.
const closeRequest = "WM_DELETE_WINDOW"

// closeGrace is how long Stop waits after closeRequest before it signals.
const closeGrace = time.Second

// Stop sends closeRequest to the application's windows unless the engine
// asked it to quit, waits until every process of its process group exited,
// and then stops the group. A launcher that exited does not end the wait
// while the application it started is left in the group, and a signal sent
// to that application is reported. An application with no window that
// accepts the request is stopped at once. An application that exited before
// any signal reports the exit status of the launched process or the signal
// that ended it.
func (s *session) Stop(ctx context.Context, quit time.Duration) (driver.Exit, error) {
	if s.app == nil {
		return driver.Exit{}, nil
	}
	var exit driver.Exit
	grace := quit
	if quit == 0 {
		exit.Request, exit.Grace, grace = closeRequest, closeGrace, closeGrace
		var sent int
		err := s.bounded(ctx, func(context.Context) error {
			var err error
			sent, err = s.closeWindows()
			return err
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
	default:
		// The application exited before kago signaled it: its own status counts.
		code, signal := s.app.Status()
		exit.Code = code
		if signal != 0 {
			exit.Crash = unix.SignalName(signal)
		}
	}
	return exit, err
}

// Changes reports XDamage notifications for the application window.
func (s *session) Changes() <-chan struct{} { return s.changes }

// Close stops owned children and releases the display connection.
func (s *session) Close() error {
	s.closeOnce.Do(func() {
		var failures []error
		if s.app != nil {
			_, _, err := s.app.Stop()
			failures = append(failures, err)
		}
		// Closing the socket, not conn, takes no round trip, so a server that
		// does not answer cannot hold teardown; stopping the compositor's
		// group ends Xwayland.
		s.end()
		s.endMu.Lock()
		failures = append(failures, s.endErr)
		s.endMu.Unlock()
		failures = append(failures, s.awaitEvents())
		s.closeErr = errors.Join(append(failures, os.RemoveAll(s.runtime))...)
	})
	return s.closeErr
}

// Inspect reports client geometry, pointer routing, focus and damage count.
// It only queries the display: it never waits for, selects or resizes a client,
// and a vanished window is reported rather than awaited.
func (s *session) Inspect(ctx context.Context) (state map[string]any, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		state, err = s.inspect(ctx)
		return err
	})
	return state, err
}

func (s *session) inspect(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	focus, err := xproto.GetInputFocus(s.conn).Reply()
	if err != nil {
		return nil, err
	}
	state := map[string]any{"application_log": s.appLog.String(), "capture_rule": "pinned subject with overlapping clients; explicit selection is step-local", "subject_window": uint32(s.subject), "captured_window": uint32(s.capturedWindow), "captured_window_title": s.windowTitle(s.capturedWindow), "runtime_directory": s.runtime, "window": uint32(s.window), "root": uint32(s.root), "size": []int{s.width, s.height}, "input_focus": uint32(focus.Focus), "active_window": uint32(s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW")), "damage_events": s.damageEvents.Load(), "capture_count": s.captureCount.Load(), "capture_duration_ns": s.captureNanos.Load(), "remapped_windows": windowIDs(s.remapped), "abandoned_windows": windowIDs(s.abandoned), "application_windows": s.describeClients()}
	exists, _, err := s.windowState(s.window)
	if err != nil || !exists {
		state["window_exists"] = false
		return state, err
	}
	state["window_exists"] = true
	state["window_title"] = s.windowTitle(s.window)
	geometry, err := xproto.GetGeometry(s.conn, xproto.Drawable(s.window)).Reply()
	if err != nil {
		return state, ignoreVanished(err)
	}
	state["client_size"] = []uint16{geometry.Width, geometry.Height}
	origin, err := xproto.TranslateCoordinates(s.conn, s.window, s.root, 0, 0).Reply()
	if err != nil {
		return state, ignoreVanished(err)
	}
	state["origin"] = []int16{origin.DstX, origin.DstY}
	pointer, err := xproto.QueryPointer(s.conn, s.window).Reply()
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
