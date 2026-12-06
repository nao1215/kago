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
	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
)

var displayPattern = regexp.MustCompile(`xwayland is running on display (:[0-9]+)`)
var waylandPattern = regexp.MustCompile(`WAYLAND_DISPLAY=([a-zA-Z0-9_.-]+)`)

type session struct {
	captureCount     atomic.Uint64
	captureNanos     atomic.Int64
	appLog           *process.Log
	pidAtom          xproto.Atom
	watched          map[xproto.Window]bool
	damageEvents     atomic.Uint64
	keymapEpoch      atomic.Uint64
	keymapGeneration uint64
	keymap           *xproto.GetKeyboardMappingReply
	runtime          string
	env              []string
	compositor       *process.Child
	app              *process.Child
	conn             *xgb.Conn
	root             xproto.Window
	window           xproto.Window
	changes          chan struct{}
	eventsDone       chan struct{}
	log              *process.Log
	width, height    int
	closeOnce        sync.Once
	closeErr         error
}

// New starts an isolated compositor and XWayland server.
func New(ctx context.Context, width, height int) (driver.Driver, error) {
	if width < 1 || height < 1 || width > 8192 || height > 8192 {
		return nil, fmt.Errorf("invalid client dimensions")
	}
	dir, err := socketDirectory([]string{os.TempDir(), os.Getenv("XDG_RUNTIME_DIR"), "/tmp"})
	if err != nil {
		return nil, err
	}
	s := &session{watched: map[xproto.Window]bool{}, runtime: dir, width: width, height: height, changes: make(chan struct{}, 1), log: process.NewLog(), appLog: process.NewLog()}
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
	if err := os.WriteFile(filepath.Join(config, "rc.xml"), []byte(`<labwc_config><core><decoration>client</decoration></core><theme><borderWidth>0</borderWidth></theme><keyboard><default/></keyboard></labwc_config>`), 0600); err != nil {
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
	timeout, cancel := context.WithTimeout(ctx, 15*time.Second)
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
	if err := xproto.ChangeWindowAttributesChecked(s.conn, s.root, xproto.CwEventMask, []uint32{xproto.EventMaskSubstructureNotify}).Check(); err != nil {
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
func (s *session) atom(name string) (xproto.Atom, error) {
	// #nosec G115 -- Atom names are fixed constants and process IDs are positive OS identifiers.
	r, err := xproto.InternAtom(s.conn, false, uint16(len(name)), name).Reply()
	if err != nil {
		return 0, err
	}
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
		switch event.(type) {
		case damage.NotifyEvent:
			s.damageEvents.Add(1)
		case xproto.MapNotifyEvent, xproto.UnmapNotifyEvent, xproto.DestroyNotifyEvent, xproto.ConfigureNotifyEvent:
		default:
			continue
		}
		select {
		case s.changes <- struct{}{}:
		default:
		}
	}
}

// Launch discovers a mapped window owned by the launched process.
func (s *session) Launch(ctx context.Context, app driver.App) error {
	paths, err := filepath.Glob("/usr/share/vulkan/icd.d/lvp_icd*.json")
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("mesa lavapipe ICD not found")
	}
	env := environment(s.env, app.Env)
	// Display routing cannot be overridden by application environment entries.
	isolated := map[string]string{"WAYLAND_DISPLAY": "", "XDG_RUNTIME_DIR": s.runtime, "VK_ICD_FILENAMES": paths[0], "GDK_BACKEND": "x11", "QT_QPA_PLATFORM": "xcb"}
	for _, entry := range s.env {
		if strings.HasPrefix(entry, "DISPLAY=") {
			isolated["DISPLAY"] = strings.TrimPrefix(entry, "DISPLAY=")
		}
	}
	env = environment(env, isolated)
	child, err := process.Start(ctx, app.Command, app.Args, env, app.Dir, s.appLog, ownedProcess())
	if err != nil {
		return err
	}
	s.app = child
	timeout, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	pidAtom, err := s.atom("_NET_WM_PID")
	if err != nil {
		return err
	}
	s.pidAtom = pidAtom
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		// #nosec G115 -- Atom names are fixed constants and process IDs are positive OS identifiers.
		window, err := s.find(s.root, pidAtom, uint32(child.PID()))
		if err != nil {
			return err
		}
		if window != 0 {
			s.window = window
			break
		}
		select {
		case <-timeout.Done():
			return fmt.Errorf("window discovery: %w: %s", timeout.Err(), s.log.String())
		case <-child.Done():
			return fmt.Errorf("application exited before its window: %s", s.appLog.String())
		case <-ticker.C:
		}
	}
	if err := s.Resize(ctx, app.Width, app.Height); err != nil {
		return err
	}
	if err := s.watchDamage(s.window); err != nil {
		return err
	}
	return s.activate(ctx)
}
func (s *session) find(root xproto.Window, pidAtom xproto.Atom, pid uint32) (xproto.Window, error) {
	tree, err := xproto.QueryTree(s.conn, root).Reply()
	if err != nil {
		return 0, err
	}
	for _, w := range tree.Children {
		prop, err := xproto.GetProperty(s.conn, false, w, pidAtom, xproto.AtomCardinal, 0, 1).Reply()
		if err != nil {
			continue
		}
		if len(prop.Value) == 4 && xgb.Get32(prop.Value) == pid {
			attrs, err := xproto.GetWindowAttributes(s.conn, w).Reply()
			if err == nil && attrs.MapState == xproto.MapStateViewable {
				return w, nil
			}
		}
		found, err := s.find(w, pidAtom, pid)
		if err == nil && found != 0 {
			return found, nil
		}
	}
	return 0, nil
}

// Resize fixes the client dimensions and waits for geometry confirmation.
func (s *session) Resize(ctx context.Context, width, height int) error {
	if width < 1 || height < 1 || width > 8192 || height > 8192 {
		return fmt.Errorf("invalid client dimensions")
	}
	motif, err := s.atom("_MOTIF_WM_HINTS")
	if err != nil {
		return err
	}
	data := make([]byte, 20)
	xgb.Put32(data, 2)
	if err := xproto.ChangePropertyChecked(s.conn, xproto.PropModeReplace, s.window, motif, motif, 32, 5, data).Check(); err != nil {
		return err
	}
	if err := xproto.ConfigureWindowChecked(s.conn, s.window, xproto.ConfigWindowX|xproto.ConfigWindowY|xproto.ConfigWindowWidth|xproto.ConfigWindowHeight, []uint32{0, 0, uint32(width), uint32(height)}).Check(); err != nil {
		return err
	}
	timeout, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		geometry, err := xproto.GetGeometry(s.conn, xproto.Drawable(s.window)).Reply()
		if err != nil {
			return err
		}
		if int(geometry.Width) == width && int(geometry.Height) == height {
			s.width = width
			s.height = height
			return nil
		}
		select {
		case <-timeout.Done():
			return fmt.Errorf("window size did not settle: %w", timeout.Err())
		case <-ticker.C:
		}
	}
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
func (s *session) Inspect(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pointer, err := xproto.QueryPointer(s.conn, s.window).Reply()
	if err != nil {
		return nil, err
	}
	focus, err := xproto.GetInputFocus(s.conn).Reply()
	if err != nil {
		return nil, err
	}
	origin, err := xproto.TranslateCoordinates(s.conn, s.window, s.root, 0, 0).Reply()
	if err != nil {
		return nil, err
	}
	active, err := s.atom("_NET_ACTIVE_WINDOW")
	if err != nil {
		return nil, err
	}
	property, err := xproto.GetProperty(s.conn, false, s.root, active, xproto.AtomWindow, 0, 1).Reply()
	if err != nil {
		return nil, err
	}
	var activeWindow uint32
	if len(property.Value) == 4 {
		activeWindow = xgb.Get32(property.Value)
	}
	return map[string]any{"application_log": s.appLog.String(), "runtime_directory": s.runtime, "window": uint32(s.window), "root": uint32(s.root), "origin": []int16{origin.DstX, origin.DstY}, "size": []int{s.width, s.height}, "pointer_root": []int16{pointer.RootX, pointer.RootY}, "pointer_client": []int16{pointer.WinX, pointer.WinY}, "input_focus": uint32(focus.Focus), "active_window": activeWindow, "damage_events": s.damageEvents.Load(), "capture_count": s.captureCount.Load(), "capture_duration_ns": s.captureNanos.Load()}, nil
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

func (s *session) activate(ctx context.Context) error {
	atom, err := s.atom("_NET_ACTIVE_WINDOW")
	if err != nil {
		return err
	}
	event := xproto.ClientMessageEvent{Format: 32, Window: s.window, Type: atom, Data: xproto.ClientMessageDataUnionData32New([]uint32{2, 0, 0, 0, 0})}
	if err := xproto.SendEventChecked(s.conn, false, s.root, xproto.EventMaskSubstructureRedirect|xproto.EventMaskSubstructureNotify, string(event.Bytes())).Check(); err != nil {
		return err
	}
	return awaitFocus(ctx, s.window, func() (xproto.Window, xproto.Window, error) {
		active, err := xproto.GetProperty(s.conn, false, s.root, atom, xproto.AtomWindow, 0, 1).Reply()
		if err != nil {
			return 0, 0, err
		}
		focus, err := xproto.GetInputFocus(s.conn).Reply()
		if err != nil {
			return 0, 0, err
		}
		var window xproto.Window
		if len(active.Value) == 4 {
			window = xproto.Window(xgb.Get32(active.Value))
		}
		return window, focus.Focus, nil
	})
}
func awaitFocus(ctx context.Context, window xproto.Window, query func() (xproto.Window, xproto.Window, error)) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		active, focus, err := query()
		if err != nil {
			return err
		}
		if active == window && focus == window {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("window %d not active and focused (active=%d focus=%d): %w", window, active, focus, ctx.Err())
		case <-ticker.C:
		}
	}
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
