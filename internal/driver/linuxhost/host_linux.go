//go:build linux

// Package linuxhost holds what the Linux drivers share about the host: the
// process groups they own, the environment they start programs with, the
// private socket directory and the resident memory of a process tree.
package linuxhost

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/process"
)

// OwnedProcess starts a child in its own process group and owns the group:
// Stop signals it and Alive reports a process left in it, such as the
// application a launcher script started before it exited. A descendant that
// calls setsid or setpgid leaves the group, so kago neither waits for nor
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
		return syscall.Kill(-pid, 0) != syscall.ESRCH
	}}
}

// HostEnvironment is env without the entries that lead to the user's desktop
// session: DBUS_SESSION_BUS_ADDRESS, through which a single-instance
// application hands its launch to an instance on the user's desktop. app.env
// can set it again.
func HostEnvironment(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		return strings.HasPrefix(entry, "DBUS_SESSION_BUS_ADDRESS=")
	})
}

// Environment returns base with overrides applied: an overridden key keeps
// only its new value.
func Environment(base []string, overrides map[string]string) []string {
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

// SocketPathLimit is the size of sun_path, terminating null included.
const SocketPathLimit = 108

// SocketDirectory creates a private directory under the first usable parent
// short enough to hold compositor sockets.
func SocketDirectory(parents []string) (string, error) {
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
		if len(filepath.Join(absolute, "kago-display-1234567890", "wayland-99"))+1 > SocketPathLimit {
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
