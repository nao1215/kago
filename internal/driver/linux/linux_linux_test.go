//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"

	"github.com/nao1215/kago/internal/process"
)

func TestIsolatedEnvironment(t *testing.T) {
	env := environment([]string{"DISPLAY=:0", "A=old", "KEEP=yes"}, map[string]string{"DISPLAY": ":9", "A": "new"})
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "DISPLAY=:0") || strings.Contains(joined, "A=old") || !strings.Contains(joined, "KEEP=yes") || !strings.Contains(joined, "DISPLAY=:9") {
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
	defer child.Stop()
	select {
	case <-log.Changed:
	case <-ctx.Done():
		t.Fatal("child not ready")
	}
	pid := child.PID()
	child.Stop()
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
	defer func() { _ = os.RemoveAll(work) }()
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

func TestAwaitFocusRequiresCompositorAndXFocus(t *testing.T) {
	calls := 0
	err := awaitFocus(context.Background(), 42, noRequest, func() (xproto.Window, xproto.Window, error) {
		calls++
		if calls == 1 {
			return 0, 42, nil
		}
		if calls == 2 {
			return 42, 0, nil
		}
		return 42, 42, nil
	})
	if err != nil || calls != 3 {
		t.Fatal(calls, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := awaitFocus(ctx, 42, noRequest, func() (xproto.Window, xproto.Window, error) { return 0, 42, nil }); err == nil {
		t.Fatal("unfocused window accepted")
	}
}

func noRequest() error { return nil }

// A compositor can drop an activation request sent before it maps the client.
func TestAwaitFocusRepeatsRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	requests := 0
	err := awaitFocus(ctx, 42, func() error { requests++; return nil }, func() (xproto.Window, xproto.Window, error) {
		if requests < 3 {
			return 0, 0, nil
		}
		return 42, 42, nil
	})
	if err != nil {
		t.Fatalf("focus after %d requests: %v", requests, err)
	}
	failed := errors.New("request failed")
	if err := awaitFocus(ctx, 42, func() error { return failed }, func() (xproto.Window, xproto.Window, error) { return 0, 0, nil }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
}

// A satisfied condition must not send a request: activating the parent of an
// open dialog would take focus away from the dialog.
func TestRepeatRequestSkipsSatisfiedCondition(t *testing.T) {
	requests := 0
	if err := repeatRequest(context.Background(), func() error { requests++; return nil }, func() (bool, error) { return true, nil }); err != nil || requests != 0 {
		t.Fatal(requests, err)
	}
}

func TestDamageLayout(t *testing.T) {
	first := &xproto.QueryExtensionReply{Present: true, FirstEvent: 90, FirstError: 150, MajorOpcode: 140}
	if err := compatibleDamage(nil, first); err != nil {
		t.Fatal(err)
	}
	otherOpcode := *first
	otherOpcode.MajorOpcode++
	if err := compatibleDamage(first, &otherOpcode); err != nil {
		t.Fatal(err)
	}
	for _, current := range []xproto.QueryExtensionReply{
		{},
		{Present: true, FirstEvent: 91, FirstError: 150},
		{Present: true, FirstEvent: 90, FirstError: 151},
	} {
		if compatibleDamage(first, &current) == nil {
			t.Fatalf("incompatible decoder layout accepted: %+v", current)
		}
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

func TestClientSelection(t *testing.T) {
	for _, test := range []struct {
		name    string
		clients []clientWindow
		current xproto.Window
		exists  bool
		want    xproto.Window
	}{
		{"initial", []clientWindow{{id: 10}, {id: 40}}, 0, false, 10},
		{"new client stacked above subject", []clientWindow{{id: 10}, {id: 40}}, 10, true, 10},
		{"subject unmapped", []clientWindow{{id: 40}}, 10, true, 10},
		{"subject destroyed", []clientWindow{{id: 40}}, 10, false, 40},
		{"no replacement", nil, 10, false, 0},
		{"popup only", []clientWindow{{id: 30, override: true}}, 0, false, 0},
		{"popup before main", []clientWindow{{id: 30, override: true}, {id: 40}}, 0, false, 40},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := chooseClient(test.clients, test.current, test.exists); got != test.want {
				t.Fatalf("got %d want %d", got, test.want)
			}
		})
	}
}

func TestFocusUsesCallerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ready := time.NewTimer(1200 * time.Millisecond)
	defer ready.Stop()
	focused := false
	err := awaitFocus(ctx, 42, noRequest, func() (xproto.Window, xproto.Window, error) {
		select {
		case <-ready.C:
			focused = true
		default:
		}
		if focused {
			return 42, 42, nil
		}
		return 0, 0, nil
	})
	if err != nil {
		t.Fatalf("focus stopped before the caller deadline: %v", err)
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

func TestSizeUsesCallerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ready := time.NewTimer(3100 * time.Millisecond)
	defer ready.Stop()
	resized := false
	err := awaitSize(ctx, 640, 480, func() (*xproto.GetGeometryReply, error) {
		select {
		case <-ready.C:
			resized = true
		default:
		}
		if resized {
			return &xproto.GetGeometryReply{Width: 640, Height: 480}, nil
		}
		return &xproto.GetGeometryReply{Width: 100, Height: 100}, nil
	})
	if err != nil {
		t.Fatalf("size settling stopped at a fixed deadline: %v", err)
	}
	cancel()
	err = awaitSize(ctx, 640, 480, func() (*xproto.GetGeometryReply, error) {
		return &xproto.GetGeometryReply{Width: 100, Height: 100}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "got 100x100, want 640x480") {
		t.Fatal(err)
	}
}

func TestSizeFailureDiagnostic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := awaitSize(ctx, 640, 480, func() (*xproto.GetGeometryReply, error) {
		return &xproto.GetGeometryReply{Width: 640, Height: 666}, nil
	})
	var size *driver.SizeError
	if !errors.As(err, &size) || size.Requested != [2]int{640, 480} || size.Observed != [2]int{640, 666} || size.Hint != "" || size.Fits() != [2]int{640, 666} {
		t.Fatalf("size error lost the sizes: %#v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
}

func TestMinimumSizeHints(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		format               byte
		kind                 xproto.Atom
		flags, width, height uint32
		length               int
		want                 [2]int
	}{
		{"minimum", 32, xproto.AtomWmSizeHints, 16, 640, 666, 72, [2]int{640, 666}},
		{"old hints", 32, xproto.AtomWmSizeHints, 16, 640, 666, 60, [2]int{640, 666}},
		{"unset", 32, xproto.AtomWmSizeHints, 0, 640, 666, 72, [2]int{}},
		{"truncated", 32, xproto.AtomWmSizeHints, 16, 640, 666, 24, [2]int{}},
		{"wrong format", 8, xproto.AtomWmSizeHints, 16, 640, 666, 72, [2]int{}},
		{"wrong type", 32, xproto.AtomString, 16, 640, 666, 72, [2]int{}},
		{"negative", 32, xproto.AtomWmSizeHints, 16, 0xffffffff, 666, 72, [2]int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, 72)
			xgb.Put32(data, tc.flags)
			xgb.Put32(data[20:], tc.width)
			xgb.Put32(data[24:], tc.height)
			got := minimumSize(&xproto.GetPropertyReply{Format: tc.format, Type: tc.kind, Value: data[:tc.length]})
			if got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestImpossibleSizeFailsBeforeWaiting(t *testing.T) {
	geometry := &xproto.GetGeometryReply{Width: 640, Height: 666}
	err := checkMinimum(640, 480, geometry, [2]int{640, 666})
	var size *driver.SizeError
	if !errors.As(err, &size) || size.Requested != [2]int{640, 480} || size.Minimum != [2]int{640, 666} || size.Hint != "WM_NORMAL_HINTS" || size.Fits() != [2]int{640, 666} {
		t.Fatalf("size error lost the minimum: %#v", err)
	}
	for _, size := range [][2]int{{640, 666}, {720, 720}} {
		if err := checkMinimum(size[0], size[1], geometry, [2]int{640, 666}); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkMinimum(640, 480, geometry, [2]int{}); err != nil {
		t.Fatal(err)
	}
}
