//go:build linux

// Package linuxhost holds what the Linux drivers share about the host: the
// state of a session's private display, the process groups they own and how
// they stop them, the environment they start programs with, the private
// socket directory, the polling loop and the resident memory of a process
// tree.
package linuxhost

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/process"
)

// Host is the state a Linux driver session holds about its private display.
// Each session embeds one.
type Host struct {
	// Runtime is the private runtime directory; Shutdown removes it.
	Runtime string
	// Env is the environment the compositor started with, which the
	// application's environment starts from.
	Env []string
	// Display names the display the application connects to.
	Display string
	// Width is the width of the display's output.
	Width int
	// Height is the height of the display's output.
	Height int
	// Timeout bounds one driver operation.
	Timeout time.Duration
	// ICD is the VK_ICD_FILENAMES of Mesa's software Vulkan driver, which
	// every application gets so it renders the same on every machine.
	ICD string
	// Log holds the compositor's output.
	Log *process.Log
	// AppLog holds the application's output.
	AppLog *process.Log
	// Compositor is the owned compositor, nil before it starts.
	Compositor *process.Child
	// App is the owned application, nil before it starts.
	App *process.Child
	// selection is what the last clipboard step copied, nil before one.
	selection *selection
	// replaced are those before it, which may still have readers.
	replaced  []*selection
	closeOnce sync.Once
	closeErr  error
}

// Output returns the application's output and its change notifications.
func (h *Host) Output() (string, <-chan struct{}) { return h.AppLog.String(), h.AppLog.Changed }

// Describe completes the state a driver's Inspect reports: the application
// log when the display answered nothing and state is nil, the tail of the
// compositor's output, and the processes in the application's group.
func (h *Host) Describe(ctx context.Context, state map[string]any) map[string]any {
	// A display that ended answers nothing; the outputs still tell why.
	if state == nil {
		state = map[string]any{"application_log": h.AppLog.String()}
	}
	state["display_server_log"] = logTail(h.Log.String())
	if h.App != nil {
		if pids, err := GroupMembers(ctx, "/proc", h.App.PID()); err == nil {
			state["processes"] = pids
		}
	}
	return state
}

// Shutdown stops the application, then runs teardown, the driver's own
// release of the display, then removes the runtime directory. It runs once;
// every call returns the joined failures of the first.
func (h *Host) Shutdown(teardown func() []error) error {
	h.closeOnce.Do(func() {
		var failures []error
		if h.App != nil {
			_, _, err := h.App.Stop()
			failures = append(failures, err)
		}
		failures = append(failures, h.releaseClipboard())
		failures = append(failures, teardown()...)
		h.closeErr = errors.Join(append(failures, os.RemoveAll(h.Runtime))...)
	})
	return h.closeErr
}

// OwnedProcess starts a child in its own process group and owns the group:
// Stop signals it and Alive reports a process left in it, such as the
// application a launcher script started before it exited. A process that
// exited and was not reaped does not count: in a container whose first
// process does not reap orphans it stays for good. A descendant that calls
// setsid or setpgid leaves the group, so kago neither waits for nor
// signals it.
func OwnedProcess() process.Options {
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
		if syscall.Kill(-pid, 0) == syscall.ESRCH {
			return false
		}
		// The signal also reaches a zombie.
		runs, err := groupRuns(context.Background(), "/proc", pid)
		return err != nil || runs
	}}
}

// hostEnvironment is env without the entries that lead to the user's desktop
// session or tie the application's look to the host. It drops
// DBUS_SESSION_BUS_ADDRESS, through which a single-instance application hands
// its launch to an instance on the user's desktop, and the host's locale
// (LANGUAGE and every LC_ entry), and sets appDefaults, so an image approved
// on one machine matches on another. app.env can set any of them again.
func hostEnvironment(env []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == "DBUS_SESSION_BUS_ADDRESS" || key == "LANGUAGE" || strings.HasPrefix(key, "LC_")
	})
	return process.Environment(env, appDefaults)
}

// appDefaults are the locale, time zone and scale every application starts
// with unless app.env sets them: English text, UTC clocks and no toolkit
// scaling, as on a CI runner.
var appDefaults = map[string]string{"LANG": "C.UTF-8", "TZ": "UTC", "GDK_SCALE": "1", "QT_SCALE_FACTOR": "1"}

// CompositorEnvironment is the host environment for a private headless
// wlroots compositor whose runtime directory is runtime: a pixman-rendered
// headless output, no route to the user's display servers and the US
// keyboard layout. extra adds or replaces entries for one compositor.
func CompositorEnvironment(runtime string, extra map[string]string) []string {
	entries := map[string]string{
		"XDG_RUNTIME_DIR": runtime, "WLR_BACKENDS": "headless", "WLR_RENDERER": "pixman", "WLR_HEADLESS_OUTPUTS": "1",
		"WAYLAND_DISPLAY": "", "DISPLAY": "", "XKB_DEFAULT_LAYOUT": "us", "XKB_DEFAULT_VARIANT": "",
	}
	maps.Copy(entries, extra)
	return process.Environment(hostEnvironment(os.Environ()), entries)
}

// lavapipeICDs matches the manifests of Mesa's software Vulkan driver,
// lavapipe: lvp_icd.json, or one per architecture such as lvp_icd.x86_64.json
// and lvp_icd.i686.json where Mesa is installed for both.
const lavapipeICDs = "/usr/share/vulkan/icd.d/lvp_icd*.json"

// softwareVulkan returns every lavapipe manifest as a VK_ICD_FILENAMES value,
// "" when Mesa's software Vulkan driver is missing. The Vulkan loader skips a
// manifest whose library does not fit the application, so a 64-bit
// application finds its driver when an i686 manifest sorts first.
func softwareVulkan() (string, error) { return icdList(lavapipeICDs) }

// icdList joins the manifests pattern matches into a VK_ICD_FILENAMES value.
func icdList(pattern string) (string, error) {
	paths, err := filepath.Glob(pattern)
	return strings.Join(paths, string(filepath.ListSeparator)), err
}

// newRuntime creates the private runtime directory of one display under
// TMPDIR, XDG_RUNTIME_DIR or /tmp, the first that holds socket paths.
func newRuntime() (string, error) {
	return socketDirectory([]string{os.TempDir(), os.Getenv("XDG_RUNTIME_DIR"), "/tmp"})
}

// IgnoreClosed drops the error of closing a connection already closed.
func IgnoreClosed(err error) error {
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// socketPathLimit is the size of sun_path, terminating null included.
const socketPathLimit = 108

// socketDirectory creates a private directory under the first usable parent
// short enough to hold compositor sockets.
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

// logTailSize is how much of a display server's output a driver's state holds.
const logTailSize = 16 << 10

// logTail returns the end of a display server's output, the part that tells
// why it stopped, for a driver's state.
func logTail(output string) string {
	if len(output) <= logTailSize {
		return output
	}
	return output[len(output)-logTailSize:]
}
