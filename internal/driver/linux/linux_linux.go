//go:build linux

// Package linux runs applications on private headless XWayland displays.
package linux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/composite"
	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
)

// Platform names the baseline namespace of approved images this driver captures.
const Platform = "linux-x11"

var displayPattern = regexp.MustCompile(`xwayland is running on display (:[0-9]+)`)
var waylandPattern = regexp.MustCompile(`WAYLAND_DISPLAY=([a-zA-Z0-9_.-]+)`)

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
	root             xproto.Window
	display          string
	window           xproto.Window
	subject          xproto.Window
	titlePattern     *regexp.Regexp
	explicitWindow   bool
	capturedWindow   xproto.Window
	atoms            map[string]xproto.Atom
	changes          chan struct{}
	eventsDone       chan struct{}
	log              *process.Log
	width, height    int
	closeOnce        sync.Once
	closeErr         error
}

// compositorConfig is labwc's rc.xml. The window rule keeps every client
// undecorated from its map request on: a decorated client that maps at the
// output size is shrunk to fit the output with its title bar and keeps that
// size before kago configures it.
const compositorConfig = `<labwc_config><core><decoration>client</decoration></core><theme><borderWidth>0</borderWidth></theme><keyboard><default/></keyboard><windowRules><windowRule identifier="*" serverDecoration="no"/></windowRules></labwc_config>`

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
	s := &session{icd: paths[0], atoms: map[string]xproto.Atom{}, watched: map[xproto.Window]bool{}, runtime: dir, width: width, height: height, changes: make(chan struct{}, 1), pongs: make(chan uint32, 4), log: process.NewLog(), appLog: process.NewLog()}
	if err := s.start(ctx); err != nil {
		_ = s.Close()
		return nil, err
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
	timeout, cancel := context.WithTimeout(ctx, driver.OperationTimeout(ctx))
	defer cancel()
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
	s.conn, err = connectDisplay(display)
	if err != nil {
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
				go s.repaint(e.Window)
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

// borderChanged records the border width of a top-level window and reports
// whether a known width changed.
func borderChanged(borders map[xproto.Window]uint16, window xproto.Window, width uint16) bool {
	old, known := borders[window]
	borders[window] = width
	return known && old != width
}

// repaint exposes window and every descendant so their clients paint again.
//
// XWayland flips a window-sized Present pixmap onto a top-level window even
// while the window still has an X11 border. When the window manager then
// removes the border, which moves the interior by the border width, XWayland
// shows the window black, in GetImage and on the compositor alike, and the
// client's next frame does not restore it. labwc removes the default
// one-pixel border of Xt clients such as xeyes right after they map, which
// races with their first flip. ClearArea with exposures set, sent after kago
// reads the ConfigureNotify, makes the clients paint a frame that stays.
// Errors are ignored: the windows may be gone, and input-only windows cannot
// be cleared.
func (s *session) repaint(window xproto.Window) {
	_ = xproto.ClearAreaChecked(s.conn, true, window, 0, 0, 0, 0).Check()
	tree, err := xproto.QueryTree(s.conn, window).Reply()
	if err != nil {
		return
	}
	for _, child := range tree.Children {
		s.repaint(child)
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
	timeout, cancel := context.WithTimeout(ctx, driver.OperationTimeout(ctx))
	defer cancel()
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
// asked it to quit, waits for its process to exit, and then stops its process
// group. An application with no window that accepts the request is stopped at once.
func (s *session) Stop(ctx context.Context, quit time.Duration) (driver.Exit, error) {
	if s.app == nil {
		return driver.Exit{}, nil
	}
	var exit driver.Exit
	grace := quit
	if quit == 0 {
		exit.Request, exit.Grace, grace = closeRequest, closeGrace, closeGrace
		sent, err := s.closeWindows()
		if err != nil {
			return exit, err
		}
		if sent == 0 {
			grace, exit.Unrequested = 0, true
		}
	}
	wait, cancel := context.WithTimeout(ctx, grace)
	defer cancel()
	select {
	case <-s.app.Done():
	case <-wait.Done():
	}
	switch terminated, killed := s.app.Stop(); {
	case killed:
		exit.Signal = "SIGTERM, then SIGKILL"
	case terminated:
		exit.Signal = "SIGTERM"
	}
	return exit, nil
}

// Changes reports XDamage notifications for the application window.
func (s *session) Changes() <-chan struct{} { return s.changes }

// Close stops owned children and releases the display connection.
func (s *session) Close() error {
	s.closeOnce.Do(func() {
		if s.app != nil {
			s.app.Stop()
		}
		if s.conn != nil {
			s.conn.Close()
		}
		if s.eventsDone != nil {
			<-s.eventsDone
		}
		if s.compositor != nil {
			s.compositor.Stop()
		}
		s.closeErr = os.RemoveAll(s.runtime)
	})
	return s.closeErr
}

func (s *session) waitDisplay(ctx context.Context) (string, string, error) {
	for {
		select {
		case <-s.log.Changed:
			display, wayland := displayNames(s.log.String())
			if display != "" && wayland != "" {
				return display, wayland, nil
			}
		case <-s.compositor.Done():
			return "", "", fmt.Errorf("compositor exited: %s", s.log.String())
		case <-ctx.Done():
			return "", "", fmt.Errorf("display startup: %w: %s", ctx.Err(), s.log.String())
		}
	}
}

func displayNames(log string) (display, wayland string) {
	if match := displayPattern.FindStringSubmatch(log); len(match) > 1 {
		display = match[1]
	}
	if match := waylandPattern.FindStringSubmatch(log); len(match) > 1 {
		wayland = match[1]
	}
	return display, wayland
}

func (s *session) waitWindowManager(ctx context.Context) error {
	return poll(ctx, inputPoll, func() (bool, error) {
		property, err := s.property(s.root, "_NET_SUPPORTING_WM_CHECK", xproto.AtomWindow, 1024)
		if err != nil {
			return false, err
		}
		for _, window := range card32s(property.Value) {
			if window == 0 {
				continue
			}
			attributes, err := xproto.GetWindowAttributes(s.conn, s.root).Reply()
			if err != nil {
				return false, err
			}
			if attributes.AllEventMasks&xproto.EventMaskSubstructureRedirect != 0 {
				return true, nil
			}
		}
		return false, nil
	}, func(err error) error { return fmt.Errorf("X11 window manager readiness: %w", err) })
}

func ownedProcess() process.Options {
	return process.Options{Attributes: &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}, Stop: func(pid int, force bool) error {
		sig := syscall.SIGTERM
		if force {
			sig = syscall.SIGKILL
		}
		err := syscall.Kill(-pid, sig)
		if err == syscall.ESRCH {
			return nil
		}
		return err
	}}
}

// Inspect reports client geometry, pointer routing, focus and damage count.
// It only queries the display: it never waits for, selects or resizes a client,
// and a vanished window is reported rather than awaited.
func (s *session) Inspect(ctx context.Context) (map[string]any, error) {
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

const socketPathLimit = 108

func socketDirectory(parents []string) (string, error) {
	var failures []error
	for _, parent := range parents {
		if parent == "" {
			continue
		}
		absolute, err := filepath.Abs(parent)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		// MkdirTemp appends at most ten decimal digits; reserve the largest socket suffix.
		if len(filepath.Join(absolute, "kago-display-1234567890", "wayland-99"))+1 > socketPathLimit {
			failures = append(failures, fmt.Errorf("socket parent is too long: %s", absolute))
			continue
		}
		dir, err := os.MkdirTemp(absolute, "kago-display-")
		if err != nil {
			failures = append(failures, err)
			continue
		}
		// #nosec G302 G703 -- This MkdirTemp-owned private directory requires owner traversal permission.
		if err := os.Chmod(dir, 0700); err != nil {
			// #nosec G703 -- MkdirTemp returned this newly created, owned directory.
			_ = os.Remove(dir)
			failures = append(failures, err)
			continue
		}
		return dir, nil
	}
	return "", diag.RuntimeDirectory.Errorf("no usable private socket directory: %w", errors.Join(failures...))
}

func init() { xgb.Logger.SetOutput(io.Discard) }

var displays struct {
	sync.Mutex
	damage *xproto.QueryExtensionReply
}

func connectDisplay(display string) (*xgb.Conn, error) {
	// xgb registers extension decoders in process-wide maps without locking readers.
	// Register before subscribing to events, and never rewrite those maps for later workers.
	displays.Lock()
	defer displays.Unlock()
	conn, err := xgb.NewConnDisplay(display)
	if err != nil {
		return nil, err
	}
	if err := initializeExtensions(conn); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func initializeExtensions(conn *xgb.Conn) error {
	if err := composite.Init(conn); err != nil {
		return err
	}
	if err := xtest.Init(conn); err != nil {
		return err
	}
	reply, err := xproto.QueryExtension(conn, 6, "DAMAGE").Reply()
	if err != nil {
		return err
	}
	if err := compatibleDamage(displays.damage, reply); err != nil {
		return err
	}
	if displays.damage == nil {
		if err := damage.Init(conn); err != nil {
			return err
		}
		displays.damage = reply
		return nil
	}
	conn.ExtLock.Lock()
	conn.Extensions["DAMAGE"] = reply.MajorOpcode
	conn.ExtLock.Unlock()
	return nil
}

func compatibleDamage(registered, current *xproto.QueryExtensionReply) error {
	if !current.Present {
		return fmt.Errorf("X11 display does not support DAMAGE")
	}
	if registered != nil && (registered.FirstEvent != current.FirstEvent || registered.FirstError != current.FirstError) {
		return fmt.Errorf("X11 DAMAGE event/error layout differs across worker displays")
	}
	return nil
}

func checkDependencies(find func(string) error, icds []string) error {
	var missing []string
	for _, name := range []string{"labwc", "Xwayland", "wlr-randr"} {
		if err := find(name); err != nil {
			missing = append(missing, name)
		}
	}
	if len(icds) == 0 {
		missing = append(missing, "Mesa lavapipe ICD (mesa-vulkan-drivers)")
	}
	if len(missing) != 0 {
		return diag.Dependencies.Errorf("missing: %s; Debian/Ubuntu: sudo apt install labwc xwayland wlr-randr mesa-vulkan-drivers", strings.Join(missing, ", "))
	}
	return nil
}
