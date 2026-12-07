//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/process"
)

func TestIsolatedEnvironment(t *testing.T) {
	env := environment([]string{"DISPLAY=:0", "A=old", "KEEP=yes"}, map[string]string{"DISPLAY": ":9", "A": "new"})
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "DISPLAY=:0") || strings.Contains(joined, "A=old") || !strings.Contains(joined, "KEEP=yes") || !strings.Contains(joined, "DISPLAY=:9") {
		t.Fatal(env)
	}
}

// TestSessionLeavesHostBus starts the display session without the host's
// session bus, so a single-instance application cannot hand its launch to
// an instance on the user's desktop.
func TestSessionLeavesHostBus(t *testing.T) {
	env := hostEnvironment([]string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus", "KEEP=yes", "DBUS_SESSION_BUS_ADDRESSX=other"})
	if !slices.Equal(env, []string{"KEEP=yes", "DBUS_SESSION_BUS_ADDRESSX=other"}) {
		t.Fatal(env)
	}
}

func TestOwnedProcessGroup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	log := process.NewLog()
	child, err := process.Start(ctx, "sh", []string{"-c", "trap '' TERM; printf ready; while :; do :; done"}, os.Environ(), "", log, ownedProcess())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, _, err := child.Stop(); err != nil {
			t.Error(err)
		}
	})
	select {
	case <-log.Changed:
	case <-ctx.Done():
		t.Fatal("child not ready")
	}
	pid := child.PID()
	if _, _, err := child.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(-pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("owned process group survived: %v", err)
	}
}

func TestLongTemporarySocketDirectory(t *testing.T) {
	long := filepath.Join(t.TempDir(), strings.Repeat("long-", 30))
	if err := os.MkdirAll(long, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", long)
	dir, err := socketDirectory([]string{os.TempDir(), "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Remove(dir); err != nil {
			t.Error(err)
		}
	}()
	if strings.HasPrefix(dir, long) || len(filepath.Join(dir, "wayland-99"))+1 > socketPathLimit {
		t.Fatalf("socket path too long: %s", dir)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("runtime permissions: %v %v", info, err)
	}
	socket := filepath.Join(dir, "wayland-0")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	// Large non-socket files continue using the caller's temporary directory.
	work, err := os.MkdirTemp("", "artifact-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(work); err != nil {
			t.Error(err)
		}
	})
	if !strings.HasPrefix(work, long) {
		t.Fatal("artifact temp directory was moved")
	}
}

func TestSocketDirectoryFailureIsCoded(t *testing.T) {
	_, err := socketDirectory([]string{filepath.Join(t.TempDir(), "absent"), strings.Repeat("x", 200)})
	code, ok := diag.Of(err)
	if !ok || code != diag.RuntimeDirectory {
		t.Fatalf("uncoded runtime directory error: %v", err)
	}
}

func TestExtensionLayout(t *testing.T) {
	first := &xproto.QueryExtensionReply{Present: true, FirstEvent: 90, FirstError: 150, MajorOpcode: 140}
	if err := compatibleLayout("DAMAGE", nil, first); err != nil {
		t.Fatal(err)
	}
	otherOpcode := *first
	otherOpcode.MajorOpcode++
	if err := compatibleLayout("DAMAGE", first, &otherOpcode); err != nil {
		t.Fatal(err)
	}
	for _, current := range []xproto.QueryExtensionReply{
		{},
		{Present: true, FirstEvent: 91, FirstError: 150},
		{Present: true, FirstEvent: 90, FirstError: 151},
	} {
		if compatibleLayout("DAMAGE", first, &current) == nil {
			t.Fatalf("incompatible decoder layout accepted: %+v", current)
		}
	}
	if err := compatibleLayout("SHAPE", nil, &xproto.QueryExtensionReply{}); err == nil || !strings.Contains(err.Error(), "does not support SHAPE") {
		t.Fatalf("missing SHAPE accepted: %v", err)
	}
}

func TestDisplayReadinessNames(t *testing.T) {
	for _, tc := range []struct{ log, display, wayland string }{
		{"", "", ""},
		{"xwayland is running on display :4", ":4", ""},
		{"WAYLAND_DISPLAY=wayland-2", "", "wayland-2"},
		{"xwayland is running on display :4\nWAYLAND_DISPLAY=wayland-2", ":4", "wayland-2"},
	} {
		display, wayland := displayNames(tc.log)
		if display != tc.display || wayland != tc.wayland {
			t.Fatal(display, wayland, tc)
		}
	}
}

func TestDependencyDiagnosticListsAllMissing(t *testing.T) {
	checked := []string{}
	err := checkDependencies(func(name string) error {
		checked = append(checked, name)
		return fmt.Errorf("missing")
	}, nil)
	if len(checked) != 3 {
		t.Fatal("dependency checks stopped early", checked)
	}
	for _, text := range []string{"KGO4004", "labwc", "Xwayland", "wlr-randr", "mesa-vulkan-drivers", "Debian/Ubuntu", "kago explain"} {
		if err == nil || !strings.Contains(err.Error(), text) {
			t.Fatalf("missing %q: %v", text, err)
		}
	}
	if err := checkDependencies(func(string) error { return nil }, []string{"lavapipe.json"}); err != nil {
		t.Fatal(err)
	}
}
