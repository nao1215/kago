//go:build linux

package wayland

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linuxhost"
	"github.com/nao1215/kago/internal/process"
)

// Platform names the baseline namespace of approved images this driver captures.
const Platform = "linux-wayland"

// The session implements the driver contract and its optional debug state.
var (
	_ driver.Driver    = (*session)(nil)
	_ driver.Inspector = (*session)(nil)
)

// output is the name wlroots gives the single headless output.
const output = "HEADLESS-1"

// swayConfig keeps every window floating and undecorated, so a window's
// client area is its whole container and sway never tiles or resizes it on
// its own. Windows never take focus from the pointer: focus changes only
// when the application or kago asks.
const swayConfig = `xwayland disable
default_border none
default_floating_border none
focus_follows_mouse no
focus_on_window_activation focus
for_window [all] floating enable, border none
output %[1]s mode --custom %[2]dx%[3]d position 0 0 scale 1
`

type session struct {
	mu         sync.Mutex
	runtime    string
	env        []string
	width      int
	height     int
	timeout    time.Duration
	log        *process.Log
	appLog     *process.Log
	compositor *process.Child
	app        *process.Child
	ipc        *ipc
	events     *ipc
	wl         *client
	dev        *devices
	damage     *watcher
	changes    chan struct{}
	// loops counts the running loops of watch.
	loops sync.WaitGroup
	// endMu guards ended, the reason the first loop of watch ended.
	endMu     sync.Mutex
	ended     error
	windows   windows
	closeOnce sync.Once
	closeErr  error
}

// New starts a private headless sway session with one output of the given size.
func New(ctx context.Context, width, height int) (driver.Driver, error) {
	if err := driver.CheckSize(width, height); err != nil {
		return nil, err
	}
	if err := checkDependencies(process.CheckExecutable); err != nil {
		return nil, err
	}
	dir, err := linuxhost.SocketDirectory([]string{os.TempDir(), os.Getenv("XDG_RUNTIME_DIR"), "/tmp"})
	if err != nil {
		return nil, err
	}
	s := &session{runtime: dir, width: width, height: height, timeout: driver.OperationTimeout(ctx), log: process.NewLog(), appLog: process.NewLog(), changes: make(chan struct{}, 1)}
	err = s.bounded(ctx, func(timeout context.Context) error { return s.start(ctx, timeout) })
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func checkDependencies(find func(string) error) error {
	if err := find("sway"); err != nil {
		return diag.Dependencies.Errorf("missing: sway; Debian/Ubuntu: sudo apt install sway")
	}
	return nil
}

// bounded runs one driver operation within the operation timeout. The
// Wayland and sway IPC reads and writes of the operation fail once its
// context ends, by its deadline or by cancellation, so no operation waits
// past either. The sock_diag query of AwaitInputRead is answered by the
// kernel and has no deadline.
func (s *session) bounded(ctx context.Context, op func(context.Context) error) error {
	if err := s.endedError(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	wl, sway := s.wl, s.ipc
	if wl != nil {
		// A write keeps the deadline of the last read; set this operation's.
		if err := armDeadline(ctx, wl.c.socket); err != nil {
			return err
		}
	}
	var interrupted error
	woken := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(woken)
		if wl != nil {
			interrupted = ignoreClosed(wl.c.socket.SetDeadline(time.Now()))
		}
		if sway != nil {
			interrupted = errors.Join(interrupted, sway.interrupt())
		}
	})
	err := op(ctx)
	if stop() || err == nil {
		return err
	}
	// The operation failed after its context ended; a socket that could
	// not be woken is part of why.
	<-woken
	return errors.Join(err, interrupted)
}

// armDeadline gives socket the deadline of ctx, none without one. It fails
// when ctx already ended, so a deadline the ending context set is never
// replaced by a later one.
func armDeadline(ctx context.Context, socket net.Conn) error {
	deadline, _ := ctx.Deadline()
	if err := socket.SetDeadline(deadline); err != nil {
		return err
	}
	return ctx.Err()
}

// start runs sway, whose lifetime is ctx, and connects to it within timeout.
func (s *session) start(ctx, timeout context.Context) error {
	config := filepath.Join(s.runtime, "sway.conf")
	if err := os.WriteFile(config, []byte(fmt.Sprintf(swayConfig, output, s.width, s.height)), 0600); err != nil {
		return err
	}
	s.env = linuxhost.Environment(linuxhost.HostEnvironment(os.Environ()), map[string]string{
		"XDG_RUNTIME_DIR": s.runtime, "WLR_BACKENDS": "headless", "WLR_RENDERER": "pixman", "WLR_HEADLESS_OUTPUTS": "1",
		"WLR_LIBINPUT_NO_DEVICES": "1", "WAYLAND_DISPLAY": "", "DISPLAY": "", "SWAYSOCK": filepath.Join(s.runtime, ipcSocket),
		"XKB_DEFAULT_LAYOUT": "us", "XKB_DEFAULT_VARIANT": "", "XKB_DEFAULT_OPTIONS": "",
	})
	child, err := process.Start(ctx, "sway", []string{"--unsupported-gpu", "-c", config}, s.env, "", s.log, linuxhost.OwnedProcess())
	if err != nil {
		return err
	}
	s.compositor = child
	display, ipcPath, err := s.waitSockets(timeout)
	if err != nil {
		return err
	}
	s.env = linuxhost.Environment(s.env, map[string]string{"WAYLAND_DISPLAY": display})
	if s.ipc, err = dialIPC(ipcPath); err != nil {
		return err
	}
	var listen func() error
	if s.events, listen, err = subscribe(timeout, ipcPath, s.changes); err != nil {
		return err
	}
	if s.wl, err = connect(timeout, s.runtime, display); err != nil {
		return err
	}
	if s.dev, err = openDevices(timeout, s.wl); err != nil {
		return err
	}
	if err := s.awaitOutput(timeout); err != nil {
		return err
	}
	if s.damage, err = watchDamage(timeout, s.runtime, display); err != nil {
		return err
	}
	s.watch(listen, func() error { return s.damage.run(s.changes) })
	return nil
}

// watch runs the loops that signal Changes: sway's window events and the
// output's damage. Changes closes once every loop ended, and the first loop
// to end makes every later operation fail with its reason, as the session
// can no longer tell when the application paints.
func (s *session) watch(loops ...func() error) {
	for _, loop := range loops {
		s.loops.Add(1)
		go func() {
			defer s.loops.Done()
			err := loop()
			s.endMu.Lock()
			defer s.endMu.Unlock()
			if s.ended == nil {
				s.ended = err
			}
		}()
	}
	go func() {
		s.loops.Wait()
		close(s.changes)
	}()
}

// endedError reports why a loop of watch ended, nil while all run.
func (s *session) endedError() error {
	s.endMu.Lock()
	defer s.endMu.Unlock()
	if s.ended == nil {
		return nil
	}
	return fmt.Errorf("the sway session stopped: %w", s.ended)
}

// ipcSocket is the name of sway's IPC socket in the runtime directory;
// SWAYSOCK tells sway where to create it.
const ipcSocket = "sway-ipc.sock"

// waitSockets waits for sway's Wayland display and IPC sockets in the
// private runtime directory.
func (s *session) waitSockets(ctx context.Context) (display, ipcPath string, err error) {
	err = linuxhost.Poll(ctx, socketPoll, func() (bool, error) {
		select {
		case <-s.compositor.Done():
			return false, errors.Join(errors.New("sway exited during startup: "+s.log.String()), s.compositor.Wait())
		default:
		}
		entries, err := os.ReadDir(s.runtime)
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			name := entry.Name()
			switch {
			case strings.HasPrefix(name, "wayland-") && !strings.HasSuffix(name, ".lock"):
				display = name
			case name == ipcSocket:
				ipcPath = filepath.Join(s.runtime, name)
			}
		}
		return display != "" && ipcPath != "", nil
	}, func(err error) error { return fmt.Errorf("sway startup: %w: %s", err, s.log.String()) })
	return display, ipcPath, err
}

// awaitOutput waits until the output has the size the session asked for.
func (s *session) awaitOutput(ctx context.Context) error {
	return linuxhost.Poll(ctx, socketPoll, func() (bool, error) {
		root, err := s.ipc.tree(ctx)
		if err != nil {
			return false, err
		}
		for _, n := range root.Nodes {
			if n.Type == "output" && n.Name == output {
				return n.Rect.Width == s.width && n.Rect.Height == s.height, nil
			}
		}
		return false, nil
	}, func(err error) error { return fmt.Errorf("sway output %dx%d: %w", s.width, s.height, err) })
}

// Changes reports pixel damage on the output and window changes.
func (s *session) Changes() <-chan struct{} { return s.changes }

// Close stops owned children and the compositor. Changes is closed when it
// returns, unless New failed before the session watched it.
func (s *session) Close() error {
	s.closeOnce.Do(func() {
		var failures []error
		if s.app != nil {
			_, _, err := s.app.Stop()
			failures = append(failures, err)
		}
		if s.damage != nil {
			failures = append(failures, s.damage.close())
		}
		for _, c := range []*ipc{s.ipc, s.events} {
			if c != nil {
				failures = append(failures, ignoreClosed(c.close()))
			}
		}
		if s.wl != nil {
			failures = append(failures, ignoreClosed(s.wl.close()))
		}
		// The closed connections end the loops of watch.
		s.loops.Wait()
		if s.compositor != nil {
			_, _, err := s.compositor.Stop()
			failures = append(failures, err)
		}
		s.closeErr = errors.Join(append(failures, os.RemoveAll(s.runtime))...)
	})
	return s.closeErr
}

// Memory sums RSS over the application's process tree, excluding sway.
func (s *session) Memory(ctx context.Context) (rss uint64, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		if s.app == nil {
			return errors.New("application not launched")
		}
		// #nosec G115 -- The operating system page size is positive.
		rss, err = linuxhost.ResidentTree(ctx, "/proc", s.app.PID(), uint64(os.Getpagesize()))
		return err
	})
	return rss, err
}

// Inspect reports the session's windows, selection and output.
func (s *session) Inspect(ctx context.Context) (state map[string]any, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		state = map[string]any{"application_log": s.appLog.String(), "runtime_directory": s.runtime, "size": []int{s.width, s.height}, "subject": s.windows.subject, "selected": s.windows.addressed(), "damage_events": s.damage.count()}
		root, err := s.ipc.tree(ctx)
		if err != nil {
			return err
		}
		var views []map[string]any
		for _, v := range root.views() {
			r := v.client()
			views = append(views, map[string]any{"id": v.ID, "app_id": v.AppID, "title": v.Name, "pid": v.PID, "focused": v.Focused, "client": []int{r.X, r.Y, r.Width, r.Height}})
		}
		state["windows"] = views
		return nil
	})
	return state, err
}
