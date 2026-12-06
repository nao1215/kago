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

var displayPattern = regexp.MustCompile(`xwayland is running on display (:[0-9]+)`)
var waylandPattern = regexp.MustCompile(`WAYLAND_DISPLAY=([a-zA-Z0-9_.-]+)`)

// The engine reaches optional driver features through these interfaces.
var (
	_ driver.WindowSelector = (*session)(nil)
	_ driver.Inspector      = (*session)(nil)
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
	if err := xproto.ChangeWindowAttributesChecked(s.conn, s.root, xproto.CwEventMask, []uint32{xproto.EventMaskSubstructureNotify | xproto.EventMaskPropertyChange}).Check(); err != nil {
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
		switch event.(type) {
		case damage.NotifyEvent:
			s.damageEvents.Add(1)
		case xproto.MapNotifyEvent, xproto.UnmapNotifyEvent, xproto.DestroyNotifyEvent, xproto.ConfigureNotifyEvent, xproto.PropertyNotifyEvent:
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
	pattern, err := regexp.Compile(app.WindowTitle)
	if err != nil {
		return err
	}
	if app.WindowTitle != "" {
		s.titlePattern = pattern
	}
	env := environment(s.env, app.Env)
	// Display routing cannot be overridden by application environment entries.
	isolated := map[string]string{"WAYLAND_DISPLAY": "", "XDG_RUNTIME_DIR": s.runtime, "VK_ICD_FILENAMES": s.icd, "GDK_BACKEND": "x11", "QT_QPA_PLATFORM": "xcb"}
	for _, entry := range s.env {
		if strings.HasPrefix(entry, "DISPLAY=") {
			isolated["DISPLAY"] = strings.TrimPrefix(entry, "DISPLAY=")
		}
	}
	env = environment(env, isolated)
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
		return fmt.Errorf("window discovery: %w; application output: %s", err, s.appLog.String())
	}
	return nil
}

type clientWindow struct {
	id       xproto.Window
	override bool
}

func (s *session) excludeExisting(parent xproto.Window) error {
	tree, err := xproto.QueryTree(s.conn, parent).Reply()
	if err != nil {
		return err
	}
	for _, window := range tree.Children {
		s.preexisting[window] = true
		if err := s.excludeExisting(window); err != nil && !vanishedWindow(err) {
			return err
		}
	}
	return nil
}

func (s *session) propertyWindow(window xproto.Window, name string) xproto.Window {
	atom, err := s.atom(name)
	if err != nil {
		return 0
	}
	property, err := xproto.GetProperty(s.conn, false, window, atom, xproto.GetPropertyTypeAny, 0, 1).Reply()
	if err != nil || len(property.Value) != 4 {
		return 0
	}
	return xproto.Window(xgb.Get32(property.Value))
}

func (s *session) clientWindows(parent xproto.Window, depth int) ([]clientWindow, error) {
	if depth > 16 {
		return nil, fmt.Errorf("X11 client tree exceeds sixteen levels")
	}
	tree, err := xproto.QueryTree(s.conn, parent).Reply()
	if err != nil {
		return nil, err
	}
	var clients []clientWindow
	for _, window := range tree.Children {
		attrs, err := xproto.GetWindowAttributes(s.conn, window).Reply()
		if err != nil || attrs.MapState != xproto.MapStateViewable || attrs.Class != xproto.WindowClassInputOutput {
			continue
		}
		if s.preexisting[window] {
			continue
		}
		// Evaluated lazily: top-level windows need no property round trips.
		if parent == s.root || s.propertyWindow(window, "WM_STATE") != 0 || s.propertyWindow(window, "_NET_WM_PID") != 0 {
			clients = append(clients, clientWindow{id: window, override: attrs.OverrideRedirect})
			continue
		}
		children, err := s.clientWindows(window, depth+1)
		if err != nil && !vanishedWindow(err) {
			return nil, err
		}
		clients = append(clients, children...)
	}
	return clients, nil
}

func chooseClient(clients []clientWindow, current xproto.Window, exists bool) xproto.Window {
	if exists {
		return current
	}
	for _, client := range clients {
		if !client.override {
			return client.id
		}
	}
	return 0
}

func (s *session) windowState(window xproto.Window) (exists, mapped bool, err error) {
	if window == 0 {
		return false, false, nil
	}
	attrs, err := xproto.GetWindowAttributes(s.conn, window).Reply()
	if _, gone := err.(xproto.WindowError); gone {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, attrs.MapState == xproto.MapStateViewable, nil
}

func (s *session) refreshTarget(ctx context.Context) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("waiting for the scenario subject or selected client: %w", err)
		}
		mapped, err := s.refreshIdentity()
		if err != nil {
			return err
		}
		if !mapped && s.applicationGone() {
			return fmt.Errorf("application exited without a mapped client window: %v", s.app.Wait())
		}
		if mapped {
			if err := s.configureTarget(ctx); err == nil {
				return nil
			} else if !vanishedWindow(err) {
				return err
			}
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

func (s *session) refreshIdentity() (bool, error) {
	exists, _, err := s.windowState(s.subject)
	if err != nil {
		return false, err
	}
	var clients []clientWindow
	if !exists {
		clients, err = s.clientWindows(s.root, 0)
		if err != nil {
			return false, err
		}
		if s.titlePattern != nil {
			eligible := clients[:0]
			for _, client := range clients {
				if s.titlePattern.MatchString(s.windowTitle(client.id)) {
					eligible = append(eligible, client)
				}
			}
			clients = eligible
		}
	}
	s.subject = chooseClient(clients, s.subject, exists)
	if s.explicitWindow {
		exists, _, err = s.windowState(s.window)
		if err != nil {
			return false, err
		}
		if !exists {
			s.explicitWindow = false
		}
	}
	if !s.explicitWindow {
		s.window = s.subject
	}
	_, mapped, err := s.windowState(s.window)
	return mapped, err
}

// applicationGone reports that the launched process and every process left in
// its process group have exited. A launcher that exits after starting the real
// client in its own group is not gone.
func (s *session) applicationGone() bool {
	if s.app == nil {
		return false
	}
	select {
	case <-s.app.Done():
	default:
		return false
	}
	return syscall.Kill(-s.app.PID(), 0) == syscall.ESRCH
}

// SelectWindow freezes the subject or active application client for one engine step.
func (s *session) SelectWindow(ctx context.Context, target driver.Window) error {
	s.explicitWindow = false
	ctx, cancel := context.WithTimeout(ctx, driver.OperationTimeout(ctx))
	defer cancel()
	if err := s.awaitShown(ctx); err != nil {
		return err
	}
	if target == "" || target == driver.Subject {
		return s.refreshTarget(ctx)
	}
	if target != driver.Active {
		return fmt.Errorf("unknown window selection %q", target)
	}
	if err := s.refreshTarget(ctx); err != nil {
		return err
	}
	// The window manager activates a newly mapped client asynchronously, so poll
	// until it reports an application client other than the subject.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		active, err := s.activeClient()
		if err != nil {
			return err
		}
		if active != 0 {
			s.window, s.explicitWindow = active, true
			return s.refreshTarget(ctx)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("window: %s found no active application client other than the subject (_NET_ACTIVE_WINDOW=%d, subject=%d, clients=%s): %w", driver.Active, s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW"), s.subject, s.describeClients(), ctx.Err())
		case <-ticker.C:
		}
	}
}

// remapAfter is how long a viewable client may stay unmapped by the
// compositor before kago maps it again, and how long kago then waits for it.
const remapAfter = time.Second

// awaitShown waits until the compositor has mapped every viewable managed client, which
// wlroots lists in _NET_CLIENT_LIST. Xwayland can commit a client's first
// frame before the compositor has paired its wl_surface with the X11 window
// (seen under load: the WL_SURFACE_SERIAL message is handled after the
// commit). wlroots 0.19 maps a paired surface only on a later commit, and
// Xwayland sends none while it waits for a frame callback an unmapped surface
// never gets, so the client stays viewable on the X side but is never shown,
// raised or activated. A client still unlisted after remapAfter is unmapped
// and mapped again once, which gives it a new wl_surface and a new pairing; a
// client the compositor does not list after that is left as it is.
func (s *session) awaitShown(ctx context.Context) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	start := time.Now()
	for {
		hidden, err := s.unshownClients()
		if err != nil || len(hidden) == 0 {
			return err
		}
		elapsed := time.Since(start)
		if elapsed >= 2*remapAfter {
			for _, window := range hidden {
				s.abandoned[window] = true
			}
			return nil
		}
		if elapsed >= remapAfter {
			for _, window := range hidden {
				if err := s.remap(window); err != nil {
					return err
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// unshownClients returns the viewable managed clients missing from
// _NET_CLIENT_LIST, leaving out clients kago already gave up on.
// Override-redirect windows such as menus are left out: the window manager does
// not manage them, wlroots did not list a Tk popup menu, and remapping one
// broke the menu's input grab.
func (s *session) unshownClients() ([]xproto.Window, error) {
	clients, err := s.clientWindows(s.root, 0)
	if err != nil || len(clients) == 0 {
		return nil, err
	}
	atom, err := s.atom("_NET_CLIENT_LIST")
	if err != nil {
		return nil, err
	}
	property, err := xproto.GetProperty(s.conn, false, s.root, atom, xproto.AtomWindow, 0, 1024).Reply()
	if err != nil {
		return nil, err
	}
	shown := map[xproto.Window]bool{}
	for offset := 0; offset+4 <= len(property.Value); offset += 4 {
		shown[xproto.Window(xgb.Get32(property.Value[offset:]))] = true
	}
	var hidden []xproto.Window
	for _, client := range clients {
		if !client.override && !shown[client.id] && !s.abandoned[client.id] {
			hidden = append(hidden, client.id)
		}
	}
	return hidden, nil
}

// remap unmaps window and asks for it to be mapped again, once per window.
func (s *session) remap(window xproto.Window) error {
	if s.remapped[window] {
		return nil
	}
	s.remapped[window] = true
	if err := xproto.UnmapWindowChecked(s.conn, window).Check(); err != nil {
		if vanishedWindow(err) {
			return nil
		}
		return err
	}
	if err := xproto.MapWindowChecked(s.conn, window).Check(); err != nil && !vanishedWindow(err) {
		return err
	}
	return nil
}

// describeClients lists the mapped application clients with their titles for diagnostics.
func (s *session) describeClients() string {
	clients, err := s.clientWindows(s.root, 0)
	if err != nil {
		return "unavailable: " + err.Error()
	}
	parts := make([]string, 0, len(clients))
	for _, client := range clients {
		kind := "normal"
		if client.override {
			kind = "override-redirect"
		}
		parts = append(parts, fmt.Sprintf("%d %s %q", client.id, kind, s.windowTitle(client.id)))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// activeClient returns the active normal application client when it is not the subject.
func (s *session) activeClient() (xproto.Window, error) {
	active := s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW")
	if active == 0 || active == s.subject {
		return 0, nil
	}
	clients, err := s.clientWindows(s.root, 0)
	if err != nil {
		return 0, err
	}
	for _, client := range clients {
		if client.id == active && !client.override {
			return active, nil
		}
	}
	return 0, nil
}

func (s *session) configureTarget(ctx context.Context) error {
	if s.window == s.subject && !s.configured[s.window] {
		if err := s.Resize(ctx, s.width, s.height); err != nil {
			return err
		}
		s.configured[s.window] = true
	}
	return s.watchDamage(s.window)
}

// Resize fixes the client dimensions and waits for geometry confirmation.
func (s *session) Resize(ctx context.Context, width, height int) error {
	if err := driver.CheckSize(width, height); err != nil {
		return err
	}
	if _, err := s.sizeObservation(width, height); err != nil {
		return err
	}
	// #nosec G115 -- CheckSize bounded both dimensions to MaxSide.
	if err := xproto.ConfigureWindowChecked(s.conn, s.window, xproto.ConfigWindowX|xproto.ConfigWindowY|xproto.ConfigWindowWidth|xproto.ConfigWindowHeight, []uint32{0, 0, uint32(width), uint32(height)}).Check(); err != nil {
		return err
	}
	timeout, cancel := context.WithTimeout(ctx, driver.OperationTimeout(ctx))
	defer cancel()
	if err := awaitSize(timeout, width, height, func() (*xproto.GetGeometryReply, error) {
		return s.sizeObservation(width, height)
	}); err != nil {
		return err
	}
	s.width, s.height = width, height
	return nil
}

func awaitSize(ctx context.Context, width, height int, query func() (*xproto.GetGeometryReply, error)) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		geometry, err := query()
		if err != nil {
			return err
		}
		if int(geometry.Width) == width && int(geometry.Height) == height {
			return nil
		}
		select {
		case <-ctx.Done():
			return diag.WindowSize.Errorf("window size did not settle: got %dx%d, want %dx%d; raise app.size to at least [%d, %d] or check application sizing constraints: %w", geometry.Width, geometry.Height, width, height, max(width, int(geometry.Width)), max(height, int(geometry.Height)), ctx.Err())
		case <-ticker.C:
		}
	}
}

func (s *session) sizeObservation(width, height int) (*xproto.GetGeometryReply, error) {
	geometry, err := xproto.GetGeometry(s.conn, xproto.Drawable(s.window)).Reply()
	if err != nil {
		return nil, err
	}
	hints, err := xproto.GetProperty(s.conn, false, s.window, xproto.AtomWmNormalHints, xproto.AtomWmSizeHints, 0, 18).Reply()
	if err != nil {
		return nil, err
	}
	return geometry, checkMinimum(width, height, geometry, minimumSize(hints))
}

func minimumSize(hints *xproto.GetPropertyReply) [2]int {
	if hints == nil || hints.Type != xproto.AtomWmSizeHints || hints.Format != 32 || len(hints.Value) < 28 || xgb.Get32(hints.Value)&16 == 0 {
		return [2]int{}
	}
	w, h := xgb.Get32(hints.Value[20:]), xgb.Get32(hints.Value[24:])
	if w > 0x7fffffff || h > 0x7fffffff {
		return [2]int{}
	}
	return [2]int{int(w), int(h)}
}

func checkMinimum(width, height int, actual *xproto.GetGeometryReply, minimum [2]int) error {
	if width >= minimum[0] && height >= minimum[1] {
		return nil
	}
	return diag.WindowSize.Errorf("requested %dx%d, observed client %dx%d; WM_NORMAL_HINTS minimum %dx%d; raise app.size to at least [%d, %d]", width, height, actual.Width, actual.Height, minimum[0], minimum[1], max(width, minimum[0]), max(height, minimum[1]))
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
	atom, err := s.atom("_NET_SUPPORTING_WM_CHECK")
	if err != nil {
		return err
	}
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		property, err := xproto.GetProperty(s.conn, false, s.root, atom, xproto.AtomWindow, 0, 1024).Reply()
		if err != nil {
			return err
		}
		for offset := 0; offset+4 <= len(property.Value); offset += 4 {
			window := xproto.Window(xgb.Get32(property.Value[offset:]))
			if window == 0 {
				continue
			}
			attributes, err := xproto.GetWindowAttributes(s.conn, s.root).Reply()
			if err != nil {
				return err
			}
			if attributes.AllEventMasks&xproto.EventMaskSubstructureRedirect != 0 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("X11 window manager readiness: %w", ctx.Err())
		case <-ticker.C:
		}
	}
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
	state := map[string]any{"application_log": s.appLog.String(), "capture_rule": "pinned subject with overlapping clients; explicit selection is step-local", "subject_window": uint32(s.subject), "captured_window": uint32(s.capturedWindow), "captured_window_title": s.windowTitle(s.capturedWindow), "runtime_directory": s.runtime, "window": uint32(s.window), "root": uint32(s.root), "size": []int{s.width, s.height}, "input_focus": uint32(focus.Focus), "active_window": uint32(s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW")), "damage_events": s.damageEvents.Load(), "capture_count": s.captureCount.Load(), "capture_duration_ns": s.captureNanos.Load()}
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

// ignoreVanished drops errors caused by a window destroyed between two requests.
func ignoreVanished(err error) error {
	if vanishedWindow(err) {
		return nil
	}
	return err
}

func (s *session) windowTitle(window xproto.Window) string {
	if window == 0 {
		return ""
	}
	for _, name := range []string{"_NET_WM_NAME", "WM_NAME"} {
		atom, err := s.atom(name)
		if err != nil {
			continue
		}
		property, err := xproto.GetProperty(s.conn, false, window, atom, xproto.GetPropertyTypeAny, 0, 1024).Reply()
		if err == nil && len(property.Value) > 0 {
			return string(property.Value)
		}
	}
	return ""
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

// activate prepares the selected client for input. Keyboard input needs the
// client active and focused; pointer input needs it on top of the stack. A
// transient of the client (its dialog) counts as the client: kago never takes
// focus or stacking from the application's own dialog.
func (s *session) activate(ctx context.Context, keyboard bool) error {
	if !keyboard {
		return s.raise(ctx)
	}
	return awaitFocus(ctx, s.window, s.requestActivation, func() (xproto.Window, xproto.Window, error) {
		focus, err := xproto.GetInputFocus(s.conn).Reply()
		if err != nil {
			return 0, 0, err
		}
		return s.inputOwner(s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW")), s.inputOwner(focus.Focus), nil
	})
}

// focusAnchor returns the top-level client containing window.
func (s *session) focusAnchor(window xproto.Window) xproto.Window {
	for range 32 {
		if window == s.window || window == 0 || window == s.root {
			return window
		}
		tree, err := xproto.QueryTree(s.conn, window).Reply()
		if err != nil {
			return window
		}
		if tree.Parent == s.root {
			return window
		}
		window = tree.Parent
	}
	return 0
}

// inputOwner returns s.window for s.window, its descendants and its transients,
// directly or through a WM_TRANSIENT_FOR chain; otherwise the top-level client.
func (s *session) inputOwner(window xproto.Window) xproto.Window {
	anchor := s.focusAnchor(window)
	for current, depth := anchor, 0; current != 0 && current != s.root && depth < 8; depth++ {
		if current == s.window {
			return s.window
		}
		current = s.propertyWindow(current, "WM_TRANSIENT_FOR")
	}
	return anchor
}

// requestInterval spaces repeated window manager requests. The window manager can
// drop an activation request for a client it has not finished mapping, which lags
// the X11 map on a busy machine, so one request is not enough.
const requestInterval = 100 * time.Millisecond

// repeatRequest polls done and, while it is false, sends request at most once per
// requestInterval. A satisfied condition sends nothing.
func repeatRequest(ctx context.Context, request func() error, done func() (bool, error)) error {
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	var sent time.Time
	for {
		ok, err := done()
		if err != nil || ok {
			return err
		}
		if time.Since(sent) >= requestInterval {
			if err := request(); err != nil {
				return err
			}
			sent = time.Now()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func awaitFocus(ctx context.Context, window xproto.Window, request func() error, query func() (xproto.Window, xproto.Window, error)) error {
	var active, focus xproto.Window
	err := repeatRequest(ctx, request, func() (bool, error) {
		var err error
		active, focus, err = query()
		return active == window && focus == window, err
	})
	if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return fmt.Errorf("window %d not active and focused (active=%d focus=%d): %w", window, active, focus, err)
	}
	return err
}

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

// requestActivation asks the window manager to activate and raise the selected client.
func (s *session) requestActivation() error {
	atom, err := s.atom("_NET_ACTIVE_WINDOW")
	if err != nil {
		return err
	}
	event := xproto.ClientMessageEvent{Format: 32, Window: s.window, Type: atom, Data: xproto.ClientMessageDataUnionData32New([]uint32{2, 0, 0, 0, 0})}
	return xproto.SendEventChecked(s.conn, false, s.root, xproto.EventMaskSubstructureRedirect|xproto.EventMaskSubstructureNotify, string(event.Bytes())).Check()
}

// raise brings the selected client, or a transient above it, to the top of the
// stack for pointer input. The window manager receives a client's ConfigureWindow
// stacking as a request and labwc ignores its stack mode, so raising goes through
// activation.
func (s *session) raise(ctx context.Context) error {
	var top xproto.Window
	err := repeatRequest(ctx, s.requestActivation, func() (bool, error) {
		clients, err := s.clientWindows(s.root, 0)
		if err != nil {
			return false, err
		}
		top = 0
		for _, client := range clients {
			if !client.override {
				top = client.id
			}
		}
		return s.inputOwner(top) == s.window, nil
	})
	if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return fmt.Errorf("window %d was not raised (top=%d): %w", s.window, top, err)
	}
	return err
}
