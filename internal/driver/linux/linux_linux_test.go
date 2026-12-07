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

func TestCard32s(t *testing.T) {
	value := make([]byte, 9)
	xgb.Put32(value, 7)
	xgb.Put32(value[4:], 0xffffffff)
	if got := card32s(value); len(got) != 2 || got[0] != 7 || got[1] != 0xffffffff {
		t.Fatalf("card32s = %v", got)
	}
	if got := card32s(nil); len(got) != 0 {
		t.Fatalf("card32s(nil) = %v", got)
	}
}

func TestBorderChanged(t *testing.T) {
	borders := map[xproto.Window]uint16{}
	if borderChanged(borders, 7, 1) {
		t.Fatal("first configure of an unknown window reported a change")
	}
	if borderChanged(borders, 7, 1) {
		t.Fatal("unchanged border reported a change")
	}
	if !borderChanged(borders, 7, 0) {
		t.Fatal("removed border not reported")
	}
	if borderChanged(borders, 7, 0) {
		t.Fatal("removal reported twice")
	}
	borders[8] = 1
	if !borderChanged(borders, 8, 0) {
		t.Fatal("border recorded at creation not compared")
	}
}
