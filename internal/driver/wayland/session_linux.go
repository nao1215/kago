//go:build linux

package wayland

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/wlwire"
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
	// Host holds the display's runtime, size, outputs and owned processes;
	// Display names sway's Wayland socket in Runtime.
	linuxhost.Host
	mu  sync.Mutex
	ipc *ipc
	wl  *wlwire.Client
	// dev is the virtual pointer and keyboard on wl.
	dev *inputDevices
	// screen copies regions of the output over wl.
	screen *capturer
	// loops holds the loops that signal Changes and why the first ended.
	loops   watchLoops
	windows windows
	// lastInput records what the last input left for the next one and for
	// AwaitInputRead.
	lastInput lastInput
	// icd is the VK_ICD_FILENAMES of Mesa's software Vulkan driver, which
	// every application gets so it renders the same on every machine.
	icd string
}

// watchLoops holds the loops of watch: sway's window events and the
// output's damage. The step operations share changes, the wait group and
// ended with the loops' goroutines.
type watchLoops struct {
	events *ipc
	damage *watcher
	// changes reports pixel damage on the output and window changes.
	changes chan struct{}
	// running counts the running loops of watch.
	running sync.WaitGroup
	// mu guards ended, the reason the first loop of watch ended.
	mu    sync.Mutex
	ended error
}

// New starts a private headless sway session with one output of the given size.
func New(ctx context.Context, width, height int) (driver.Driver, error) {
	if err := gui.CheckSize(width, height); err != nil {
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
	s := &session{Host: linuxhost.Host{Runtime: dir, Width: width, Height: height, Timeout: driver.OperationTimeout(ctx), Log: process.NewLog(), AppLog: process.NewLog()}, loops: watchLoops{changes: make(chan struct{}, 1)}, icd: icd}
	err = s.bounded(ctx, func(timeout context.Context) error { return s.start(ctx, timeout) })
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func checkDependencies(find func(string) error, icd string) error {
	var missing []string
	if err := find("sway"); err != nil {
		missing = append(missing, "sway")
	}
	if icd == "" {
		missing = append(missing, "Mesa lavapipe ICD (mesa-vulkan-drivers)")
	}
	if len(missing) != 0 {
		return diag.Dependencies.Errorf("missing: %s; Debian/Ubuntu: sudo apt install sway mesa-vulkan-drivers", strings.Join(missing, ", "))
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
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	wl, sway := s.wl, s.ipc
	if wl != nil {
		// A write keeps the deadline of the last read; set this operation's.
		if err := wlwire.ArmDeadline(ctx, wl.C.Socket()); err != nil {
			return err
		}
	}
	var interrupted error
	woken := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(woken)
		if wl != nil {
			interrupted = linuxhost.IgnoreClosed(wl.C.Socket().SetDeadline(time.Now()))
		}
		if sway != nil {
			interrupted = errors.Join(interrupted, sway.interrupt())
		}
	})
	err := op(ctx)
	woke := !stop()
	if err == nil {
		return nil
	}
	// A failure once the context ended has that end as its cause: a write
	// the socket's deadline stopped reports only an i/o timeout, which a
	// caller whose wait expired would take for a broken connection. The
	// deadline armed above can stop it before the wake-up runs, and even
	// before the context's own timer fires.
	if deadline, ok := ctx.Deadline(); ok && errors.Is(err, os.ErrDeadlineExceeded) && !time.Now().Before(deadline) {
		<-ctx.Done()
	}
	if cause := ctx.Err(); cause != nil && !errors.Is(err, cause) {
		err = fmt.Errorf("%w: %w", cause, err)
	}
	if !woke {
		return err
	}
	// A socket that could not be woken is part of why it failed.
	<-woken
	return errors.Join(err, interrupted)
}

// start runs sway, whose lifetime is ctx, and connects to it within timeout.
func (s *session) start(ctx, timeout context.Context) error {
	config := filepath.Join(s.Runtime, "sway.conf")
	if err := os.WriteFile(config, []byte(fmt.Sprintf(swayConfig, output, s.Width, s.Height)), 0600); err != nil {
		return err
	}
	s.Env = linuxhost.CompositorEnvironment(s.Runtime, map[string]string{
		"WLR_LIBINPUT_NO_DEVICES": "1", "SWAYSOCK": filepath.Join(s.Runtime, ipcSocket), "XKB_DEFAULT_OPTIONS": "",
	})
	child, err := process.Start(ctx, "sway", []string{"--unsupported-gpu", "-c", config}, s.Env, "", s.Log, linuxhost.OwnedProcess())
	if err != nil {
		return err
	}
	s.Compositor = child
	display, ipcPath, err := s.waitSockets(timeout)
	if err != nil {
		return err
	}
	s.Display = display
	s.Env = process.Environment(s.Env, map[string]string{"WAYLAND_DISPLAY": display})
	if s.ipc, err = dialIPC(ipcPath); err != nil {
		return err
	}
	var listen func() error
	if s.loops.events, listen, err = subscribe(timeout, ipcPath, s.loops.changes); err != nil {
		return err
	}
	if s.wl, err = wlwire.Connect(timeout, s.Runtime, display); err != nil {
		return err
	}
	if s.screen, err = openCapture(s.wl); err != nil {
		return err
	}
	if s.dev, err = openDevices(timeout, s.wl); err != nil {
		return err
	}
	if err := s.awaitOutput(timeout); err != nil {
		return err
	}
	if s.loops.damage, err = watchDamage(timeout, s.Runtime, display); err != nil {
		return err
	}
	s.watch(listen, func() error { return s.loops.damage.run(s.loops.changes) })
	return nil
}

// watch runs the loops that signal Changes: sway's window events and the
// output's damage. Changes closes once every loop ended, and the first loop
// to end makes every later operation fail with its reason, as the session
// can no longer tell when the application paints.
func (s *session) watch(loops ...func() error) {
	for _, loop := range loops {
		s.loops.running.Add(1)
		go func() {
			defer s.loops.running.Done()
			err := loop()
			s.loops.mu.Lock()
			defer s.loops.mu.Unlock()
			if s.loops.ended == nil {
				s.loops.ended = err
			}
		}()
	}
	go func() {
		s.loops.running.Wait()
		close(s.loops.changes)
	}()
}

// endedError reports why a loop of watch ended, nil while all run.
func (s *session) endedError() error {
	s.loops.mu.Lock()
	defer s.loops.mu.Unlock()
	if s.loops.ended == nil {
		return nil
	}
	return fmt.Errorf("the sway session stopped: %w", s.loops.ended)
}

// ipcSocket is the name of sway's IPC socket in the runtime directory;
// SWAYSOCK tells sway where to create it.
const ipcSocket = "sway-ipc.sock"

// waitSockets waits for sway's Wayland display and IPC sockets in the
// private runtime directory.
func (s *session) waitSockets(ctx context.Context) (display, ipcPath string, err error) {
	err = kit.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		select {
		case <-s.Compositor.Done():
			return false, errors.Join(errors.New("sway exited during startup: "+s.Log.String()), s.Compositor.Wait())
		default:
		}
		entries, err := os.ReadDir(s.Runtime)
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			name := entry.Name()
			switch {
			case strings.HasPrefix(name, "wayland-") && !strings.HasSuffix(name, ".lock"):
				display = name
			case name == ipcSocket:
				ipcPath = filepath.Join(s.Runtime, name)
			}
		}
		return display != "" && ipcPath != "", nil
	}, func(err error) error { return fmt.Errorf("sway startup: %w: %s", err, s.Log.String()) })
	return display, ipcPath, err
}

// awaitOutput waits until the output has the size the session asked for.
func (s *session) awaitOutput(ctx context.Context) error {
	return kit.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		root, err := s.ipc.tree(ctx)
		if err != nil {
			return false, err
		}
		for _, n := range root.Nodes {
			if n.Type == "output" && n.Name == output {
				return n.Rect.Width == s.Width && n.Rect.Height == s.Height, nil
			}
		}
		return false, nil
	}, func(err error) error { return fmt.Errorf("sway output %dx%d: %w", s.Width, s.Height, err) })
}

// Changes reports pixel damage on the output and window changes.
func (s *session) Changes() <-chan struct{} { return s.loops.changes }

// Close stops owned children and the compositor. Changes is closed when it
// returns, unless New failed before the session watched it.
func (s *session) Close() error {
	return s.Shutdown(func() []error {
		var failures []error
		if s.loops.damage != nil {
			failures = append(failures, s.loops.damage.close())
		}
		for _, c := range []*ipc{s.ipc, s.loops.events} {
			if c != nil {
				failures = append(failures, linuxhost.IgnoreClosed(c.close()))
			}
		}
		if s.wl != nil {
			failures = append(failures, linuxhost.IgnoreClosed(s.wl.Close()))
		}
		// The closed connections end the loops of watch.
		s.loops.running.Wait()
		if s.Compositor != nil {
			_, _, err := s.Compositor.Stop()
			failures = append(failures, err)
		}
		return failures
	})
}

// Memory sums RSS over the application's process tree, excluding sway.
func (s *session) Memory(ctx context.Context) (rss uint64, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		rss, err = linuxhost.Memory(ctx, s.App)
		return err
	})
	return rss, err
}

// Inspect reports the windows, the selection, the addressed window's
// geometry, the keyboard focus and where kago last put the pointer, under
// the X11 driver's names. It only reads sway's tree: it never waits for,
// selects or resizes a window, and a vanished window is reported rather
// than awaited.
func (s *session) Inspect(ctx context.Context) (state map[string]any, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		root, err := s.ipc.tree(ctx)
		if err != nil {
			return err
		}
		state = s.inspect(root.views())
		return nil
	})
	return s.Describe(ctx, state), err
}

func (s *session) inspect(views []node) map[string]any {
	addressed := s.windows.addressed()
	state := map[string]any{"application_log": s.AppLog.String(), "runtime_directory": s.Runtime, "size": []int{s.Width, s.Height}, "subject_window": s.windows.subject, "window": addressed, "captured_window": addressed, "capture_rule": "addressed window as the output shows it, clipped to the output", "window_exists": false, "input_focus": int64(0), "active_window": int64(0), "damage_events": s.loops.damage.count()}
	windows := make([]map[string]any, 0, len(views))
	var origin image.Point
	for _, v := range views {
		r := v.client()
		windows = append(windows, map[string]any{"id": v.ID, "app_id": v.AppID, "title": v.Name, "pid": v.PID, "focused": v.Focused, "client": []int{r.X, r.Y, r.Width, r.Height}})
		if v.Focused {
			state["input_focus"], state["active_window"] = v.ID, v.ID
		}
		if addressed != 0 && v.ID == addressed {
			origin = image.Pt(r.X, r.Y)
			state["window_exists"], state["window_title"], state["client_size"], state["origin"] = true, v.Name, []int{r.Width, r.Height}, []int{r.X, r.Y}
		}
	}
	state["application_windows"] = windows
	if s.dev != nil && s.dev.moved {
		state["pointer_root"] = []int{s.dev.at.X, s.dev.at.Y}
		if state["window_exists"] == true {
			state["pointer_client"] = []int{s.dev.at.X - origin.X, s.dev.at.Y - origin.Y}
		}
	}
	return state
}
