//go:build linux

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
	"syscall"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/composite"
	"github.com/jezek/xgb/damage"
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
