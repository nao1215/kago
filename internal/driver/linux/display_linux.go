//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/composite"
	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/shape"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/process"
)

var displayPattern = regexp.MustCompile(`xwayland is running on display (:[0-9]+)`)

var waylandPattern = regexp.MustCompile(`WAYLAND_DISPLAY=([a-zA-Z0-9_.-]+)`)

// compositorConfig is labwc's rc.xml. The window rule keeps every client
// undecorated from its map request on: a decorated client that maps at the
// output size is shrunk to fit the output with its title bar and keeps that
// size before kago configures it.
const compositorConfig = `<labwc_config><core><decoration>client</decoration></core><theme><borderWidth>0</borderWidth></theme><keyboard><default/></keyboard><windowRules><windowRule identifier="*" serverDecoration="no"/></windowRules></labwc_config>`

func (s *session) waitDisplay(ctx context.Context) (string, string, error) {
	for {
		select {
		case <-s.log.Changed:
			display, wayland := displayNames(s.log.String())
			if display != "" && wayland != "" {
				return display, wayland, nil
			}
		case <-s.compositor.Done():
			// Done fires when the compositor is reaped, possibly before its
			// last lines reach the log; Wait reads the output to its end
			// first, so the error carries what the compositor printed.
			exit := s.compositor.Wait()
			return "", "", errors.Join(fmt.Errorf("compositor exited: %s", s.log.String()), exit)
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

// ownedProcess starts a child in its own process group and owns the group:
// Stop signals it and Alive reports a process left in it, such as the
// application a launcher script started before it exited. A descendant that
// calls setsid or setpgid leaves the group, so kago neither waits for nor
// signals it.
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
	}, Alive: func(pid int) bool {
		return syscall.Kill(-pid, 0) != syscall.ESRCH
	}}
}

// hostEnvironment is env without the entries that lead to the user's desktop
// session: DBUS_SESSION_BUS_ADDRESS, through which a single-instance
// application hands its launch to an instance on the user's desktop. app.env
// can set it again.
func hostEnvironment(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		return strings.HasPrefix(entry, "DBUS_SESSION_BUS_ADDRESS=")
	})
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
			failures = append(failures, err, os.Remove(dir))
			continue
		}
		return dir, nil
	}
	return "", diag.RuntimeDirectory.Errorf("no usable private socket directory: %w", errors.Join(failures...))
}

func init() { xgb.Logger.SetOutput(io.Discard) }

// displays holds, per extension with events, the layout whose decoders xgb
// registered for the process.
var displays struct {
	sync.Mutex
	layouts map[string]*xproto.QueryExtensionReply
}

// connectDisplay connects to the local X display, such as ":3", over a socket
// kago owns, so ending the session can close it under requests that would
// otherwise wait for good. Ending ctx interrupts the setup and the extension
// queries.
func connectDisplay(ctx context.Context, display string) (*xgb.Conn, net.Conn, error) {
	number, ok := strings.CutPrefix(display, ":")
	if !ok || number == "" || strings.Trim(number, "0123456789") != "" {
		return nil, nil, fmt.Errorf("unsupported X11 display %q", display)
	}
	var dialer net.Dialer
	socket, err := dialer.DialContext(ctx, "unix", "/tmp/.X11-unix/X"+number)
	if err != nil {
		return nil, nil, err
	}
	// A past deadline fails the socket's pending and later reads and writes.
	interrupted := make(chan error, 1)
	interrupt := context.AfterFunc(ctx, func() { interrupted <- socket.SetDeadline(time.Unix(1, 0)) })
	conn, err := handshake(socket)
	if !interrupt() {
		if conn != nil {
			conn.Close()
		}
		err = errors.Join(fmt.Errorf("X11 connection setup: %w", ctx.Err()), <-interrupted, err)
	}
	if err != nil {
		return nil, nil, errors.Join(err, ignoreClosed(socket.Close()))
	}
	return conn, socket, nil
}

// handshake runs the X11 connection setup on socket and registers the
// extensions kago uses.
func handshake(socket net.Conn) (*xgb.Conn, error) {
	// xgb registers extension decoders in process-wide maps without locking readers.
	// Register before subscribing to events, and never rewrite those maps for later workers.
	displays.Lock()
	defer displays.Unlock()
	conn, err := xgb.NewConnNet(socket)
	if err != nil {
		return nil, err
	}
	if err := initializeExtensions(conn); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// ignoreClosed drops the error of closing a connection that was already closed.
func ignoreClosed(err error) error {
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// stallGrace is how long an operation may run past its deadline before the
// X server counts as not answering: a request blocked on its reply observes
// no deadline.
const stallGrace = 2 * time.Second

// bounded runs one driver operation within the operation timeout. An
// operation still running stallGrace after its deadline or after ctx ended
// waits on an X server that does not answer, such as one an application
// grabbed: bounded ends the display session, which makes the pending request
// fail, and returns an error that says so. Every later operation fails with
// that error at once.
func (s *session) bounded(ctx context.Context, op func(context.Context) error) error {
	if err := s.endedError(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	returned, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-returned:
			return
		case <-ctx.Done():
		}
		grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), stallGrace)
		defer cancel()
		select {
		case <-returned:
		case <-grace.Done():
			s.end()
		}
	}()
	err := op(ctx)
	close(returned)
	<-watched
	if ended := s.endedError(); ended != nil {
		return errors.Join(ended, err)
	}
	return err
}

// end ends the display session once: it closes the X11 socket, so every
// pending and later request fails at once, and stops the compositor's
// process group, which holds Xwayland.
func (s *session) end() {
	s.endMu.Lock()
	if s.ended {
		s.endMu.Unlock()
		return
	}
	s.ended = true
	socket := s.socket
	s.endMu.Unlock()
	var failures []error
	if socket != nil {
		failures = append(failures, ignoreClosed(socket.Close()))
	}
	if s.compositor != nil {
		_, _, err := s.compositor.Stop()
		failures = append(failures, err)
	}
	s.endMu.Lock()
	s.endErr = errors.Join(failures...)
	s.endMu.Unlock()
}

// awaitEvents waits up to stallGrace for the event loop to stop after end
// closed its socket; teardown goes on either way.
func (s *session) awaitEvents() error {
	if s.eventsDone == nil {
		return nil
	}
	wait, cancel := context.WithTimeout(context.Background(), stallGrace)
	defer cancel()
	select {
	case <-s.eventsDone:
		return nil
	case <-wait.Done():
		return errors.New("the X11 event loop did not stop after its connection closed")
	}
}

// adopt records the X11 socket that end closes, closing it at once when the
// session already ended.
func (s *session) adopt(socket net.Conn) error {
	s.endMu.Lock()
	s.socket = socket
	ended := s.ended
	s.endMu.Unlock()
	if ended {
		return errors.Join(s.endedError(), ignoreClosed(socket.Close()))
	}
	return nil
}

// endedError reports that bounded ended the display session, nil before.
func (s *session) endedError() error {
	s.endMu.Lock()
	defer s.endMu.Unlock()
	if !s.ended {
		return nil
	}
	return fmt.Errorf("the X11 display did not answer within the operation timeout %s and %s more; kago ended the display session", s.timeout, stallGrace)
}

func initializeExtensions(conn *xgb.Conn) error {
	if err := composite.Init(conn); err != nil {
		return err
	}
	if err := xtest.Init(conn); err != nil {
		return err
	}
	if err := registerExtension(conn, "DAMAGE", damage.Init); err != nil {
		return err
	}
	return registerExtension(conn, "SHAPE", shape.Init)
}

// registerExtension makes the extension name usable on conn. Its init
// registers the event and error decoders in process-wide maps, so it runs
// for the first display only; a later display must use the same event and
// error numbers and only records its opcode. The caller holds displays.
func registerExtension(conn *xgb.Conn, name string, init func(*xgb.Conn) error) error {
	// #nosec G115 -- Extension names are short constants.
	reply, err := xproto.QueryExtension(conn, uint16(len(name)), name).Reply()
	if err != nil {
		return err
	}
	registered := displays.layouts[name]
	if err := compatibleLayout(name, registered, reply); err != nil {
		return err
	}
	if registered == nil {
		if err := init(conn); err != nil {
			return err
		}
		if displays.layouts == nil {
			displays.layouts = map[string]*xproto.QueryExtensionReply{}
		}
		displays.layouts[name] = reply
		return nil
	}
	conn.ExtLock.Lock()
	conn.Extensions[name] = reply.MajorOpcode
	conn.ExtLock.Unlock()
	return nil
}

func compatibleLayout(name string, registered, current *xproto.QueryExtensionReply) error {
	if !current.Present {
		return fmt.Errorf("X11 display does not support %s", name)
	}
	if registered != nil && (registered.FirstEvent != current.FirstEvent || registered.FirstError != current.FirstError) {
		return fmt.Errorf("X11 %s event/error layout differs across worker displays", name)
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
