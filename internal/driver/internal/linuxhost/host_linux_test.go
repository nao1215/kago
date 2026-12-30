//go:build linux

package linuxhost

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

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/process"
	"golang.org/x/sys/unix"
)

// TestSessionLeavesHostBus starts the display session without the host's
// session bus, so a single-instance application cannot hand its launch to
// an instance on the user's desktop.
func TestSessionLeavesHostBus(t *testing.T) {
	env := hostEnvironment([]string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus", "KEEP=yes", "DBUS_SESSION_BUS_ADDRESSX=other"})
	if !slices.Equal(env[:2], []string{"KEEP=yes", "DBUS_SESSION_BUS_ADDRESSX=other"}) || len(env) != 2+len(appDefaults) {
		t.Fatal(env)
	}
}

// TestHostEnvironmentReplacesLocale starts applications in English, in UTC and
// unscaled whatever the host uses, and keeps what app.env sets over that.
func TestHostEnvironmentReplacesLocale(t *testing.T) {
	host := []string{"LANG=ja_JP.UTF-8", "LC_ALL=ja_JP.UTF-8", "LC_TIME=ja_JP.UTF-8", "LANGUAGE=ja", "TZ=Asia/Tokyo", "GDK_SCALE=2", "QT_SCALE_FACTOR=2", "LCX=keep"}
	env := hostEnvironment(host)
	slices.Sort(env)
	if want := []string{"GDK_SCALE=1", "LANG=C.UTF-8", "LCX=keep", "QT_SCALE_FACTOR=1", "TZ=UTC"}; !slices.Equal(env, want) {
		t.Fatalf("hostEnvironment(%q) = %q, want %q", host, env, want)
	}
	app := process.Environment(env, map[string]string{"LANG": "ja_JP.UTF-8", "TZ": "Asia/Tokyo"})
	for _, want := range []string{"LANG=ja_JP.UTF-8", "TZ=Asia/Tokyo"} {
		if !slices.Contains(app, want) {
			t.Errorf("app.env lost %s: %q", want, app)
		}
	}
}

// TestCompositorEnvironment routes a compositor to its own runtime directory
// and headless output, and lets one compositor add or replace entries.
func TestCompositorEnvironment(t *testing.T) {
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("WLR_RENDERER", "gles2")
	env := CompositorEnvironment("/run/kago", map[string]string{"WLR_RENDERER": "vulkan", "EXTRA": "1"})
	for _, want := range []string{"XDG_RUNTIME_DIR=/run/kago", "WLR_BACKENDS=headless", "WLR_HEADLESS_OUTPUTS=1", "WAYLAND_DISPLAY=", "DISPLAY=", "XKB_DEFAULT_LAYOUT=us", "XKB_DEFAULT_VARIANT=", "WLR_RENDERER=vulkan", "EXTRA=1"} {
		if !slices.Contains(env, want) {
			t.Errorf("environment lacks %s", want)
		}
	}
	for _, unwanted := range []string{"WAYLAND_DISPLAY=wayland-0", "WLR_RENDERER=gles2", "WLR_RENDERER=pixman"} {
		if slices.Contains(env, unwanted) {
			t.Errorf("environment keeps %s", unwanted)
		}
	}
}

func TestIgnoreClosed(t *testing.T) {
	if err := IgnoreClosed(fmt.Errorf("close: %w", net.ErrClosed)); err != nil {
		t.Fatal("a closed connection reported", err)
	}
	if err := IgnoreClosed(syscall.EPIPE); !errors.Is(err, syscall.EPIPE) {
		t.Fatal("another error dropped", err)
	}
}

func TestOwnedProcessGroup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	log := process.NewLog()
	child, err := process.Start(ctx, "sh", []string{"-c", "trap '' TERM; printf ready; while :; do :; done"}, os.Environ(), "", log, OwnedProcess())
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

func TestLogTailKeepsTheEnd(t *testing.T) {
	if got := logTail("short"); got != "short" {
		t.Fatalf("logTail = %q", got)
	}
	long := strings.Repeat("a", logTailSize) + "Server aborting"
	if got := logTail(long); len(got) != logTailSize || !strings.HasSuffix(got, "Server aborting") {
		t.Fatalf("logTail kept %d bytes ending %q", len(got), got[len(got)-20:])
	}
}

// TestShutdownOnce runs the driver's teardown once, removes the runtime
// directory after it, and returns the first result to every later call.
func TestShutdownOnce(t *testing.T) {
	runtime := t.TempDir()
	h := &Host{Runtime: runtime}
	failure := errors.New("teardown failed")
	calls := 0
	teardown := func() []error {
		calls++
		if _, err := os.Stat(runtime); err != nil {
			t.Errorf("runtime directory gone before teardown: %v", err)
		}
		return []error{nil, failure}
	}
	for range 2 {
		if err := h.Shutdown(teardown); !errors.Is(err, failure) {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("teardown ran %d times", calls)
	}
	if _, err := os.Stat(runtime); !os.IsNotExist(err) {
		t.Fatalf("runtime directory left: %v", err)
	}
}

// TestDescribeWithoutDisplay reports the outputs when the display answered
// nothing, and keeps what the driver reported otherwise.
func TestDescribeWithoutDisplay(t *testing.T) {
	h := &Host{Log: process.NewLog(), AppLog: process.NewLog()}
	for log, text := range map[*process.Log]string{h.Log: "compositor", h.AppLog: "application"} {
		if _, err := log.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	state := h.Describe(context.Background(), nil)
	if state["application_log"] != "application" || state["display_server_log"] != "compositor" {
		t.Fatal(state)
	}
	if _, ok := state["processes"]; ok {
		t.Fatal(state)
	}
	state = h.Describe(context.Background(), map[string]any{"window": 7})
	if state["window"] != 7 || state["application_log"] != nil || state["display_server_log"] != "compositor" {
		t.Fatal(state)
	}
}

// TestICDListKeepsEveryManifest checks that a host with lavapipe for two
// architectures passes both manifests, so the loader picks the one that fits
// the application whichever sorts first, and that none yields "".
func TestICDListKeepsEveryManifest(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"lvp_icd.i686.json", "lvp_icd.x86_64.json", "radeon_icd.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := icdList(filepath.Join(dir, "lvp_icd*.json"))
	want := filepath.Join(dir, "lvp_icd.i686.json") + ":" + filepath.Join(dir, "lvp_icd.x86_64.json")
	if err != nil || got != want {
		t.Fatalf("icdList = %q, %v; want %q", got, err, want)
	}
	if got, err := icdList(filepath.Join(t.TempDir(), "lvp_icd*.json")); err != nil || got != "" {
		t.Fatalf("no manifest gave %q, %v", got, err)
	}
}

// TestGroupAliveWithoutInit proves that a process nobody reaps does not keep
// its group alive. In a container whose first process does not reap orphans,
// the child of a launcher stays a zombie after it exited, and every scenario
// waited for it and was reported as stopped by force.
func TestGroupAliveWithoutInit(t *testing.T) {
	// The test process takes orphans over, as such a first process does.
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 0, 0, 0, 0); err != nil {
			t.Error(err)
		}
	})
	child, err := process.Start(context.Background(), "sh", []string{"-c", "sleep 0.3 & exit 0"}, os.Environ(), "", process.NewLog(), OwnedProcess())
	if err != nil {
		t.Fatal(err)
	}
	if !child.Running() {
		t.Error("the group is not running while the launcher's child is")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if !child.AwaitExit(ctx) {
		t.Error("the group still runs after its last process exited")
	}
	_, killed, err := child.Stop()
	if err != nil || killed {
		t.Errorf("stop: killed=%t err=%v", killed, err)
	}
	// Reap the orphan.
	var status syscall.WaitStatus
	if _, err := syscall.Wait4(-child.PID(), &status, 0, nil); err != nil {
		t.Errorf("no orphan was left to reap: %v", err)
	}
}
