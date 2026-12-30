//go:build linux

package linuxhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/driver"
)

func procFixture(t *testing.T, root string, pid, parent int, pages uint64) {
	t.Helper()
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	fields := make([]string, 22)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0] = "S"
	fields[1] = strconv.Itoa(parent)
	fields[19] = "123"
	fields[21] = strconv.FormatUint(pages, 10)
	data := fmt.Sprintf("%d (name with ) parentheses) %s\n", pid, strings.Join(fields, " "))
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestResidentTree(t *testing.T) {
	root := t.TempDir()
	procFixture(t, root, 10, 1, 2)
	procFixture(t, root, 11, 10, 3)
	procFixture(t, root, 12, 11, 5)
	procFixture(t, root, 20, 1, 90)
	rss, err := residentTree(context.Background(), root, 10, 4096)
	if err != nil || rss != 40960 {
		t.Fatal(rss, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := residentTree(ctx, root, 10, 4096); err == nil {
		t.Fatal("cancellation ignored")
	}
	if _, err := residentTree(context.Background(), root, 99, 4096); !errors.Is(err, driver.ErrExited) {
		t.Fatal("a missing root is not reported as exited:", err)
	}
	if _, err := residentTree(context.Background(), root, 10, ^uint64(0)); err == nil {
		t.Fatal("overflow accepted")
	}
	if err := os.Remove(filepath.Join(root, "12", "stat")); err != nil {
		t.Fatal(err)
	}
	rss, err = residentTree(context.Background(), root, 10, 4096)
	if err != nil || rss != 20480 {
		t.Fatal("vanished child", rss, err)
	}
}

// TestResidentTreeRejectsUnreadableSamples proves a page count whose sum
// overflows, or a stat in the tree that does not parse, fails the sample
// instead of reporting a wrong size.
func TestResidentTreeRejectsUnreadableSamples(t *testing.T) {
	root := t.TempDir()
	procFixture(t, root, 10, 1, ^uint64(0))
	procFixture(t, root, 11, 10, 1)
	if _, err := residentTree(context.Background(), root, 10, 1); err == nil || err.Error() != "RSS sum overflow" {
		t.Fatalf("overflowing page sum: %v", err)
	}
	root = t.TempDir()
	procFixture(t, root, 10, 1, 2)
	if err := os.MkdirAll(filepath.Join(root, "11"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "11", "stat"), []byte("11 (x) S"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := residentTree(context.Background(), root, 10, 4096); err == nil || !strings.Contains(err.Error(), "short process stat") {
		t.Fatalf("unparsable process in the tree: %v", err)
	}
	if _, err := residentTree(context.Background(), filepath.Join(root, "absent"), 10, 4096); err == nil {
		t.Fatal("missing proc filesystem accepted")
	}
}
func TestResidentStatErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stat")
	numeric := func(field int) string {
		fields := strings.Fields("S 1 1 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 123 0 7")
		fields[field] = "x"
		return "1 (bad number) " + strings.Join(fields, " ")
	}
	for _, text := range []string{"", "1 missing fields", "1 (short) S 0", numeric(1), numeric(2), numeric(21)} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readResident(path); err == nil {
			t.Fatal("bad stat accepted", text)
		}
	}
	if _, err := readResident(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("missing stat accepted")
	}
}

func TestResidentCurrentProcess(t *testing.T) {
	rss, err := Resident(context.Background(), os.Getpid())
	if err != nil || rss == 0 {
		t.Fatal("live proc RSS", rss, err)
	}
}

// TestMemoryBeforeLaunch reports a missing application instead of reading
// a process tree.
func TestMemoryBeforeLaunch(t *testing.T) {
	if rss, err := Memory(context.Background(), nil); err == nil || rss != 0 {
		t.Fatalf("Memory without an application returned %d, %v", rss, err)
	}
}

func TestResidentGroupAfterLauncherExit(t *testing.T) {
	root := t.TempDir()
	procFixture(t, root, 11, 1, 3)
	procFixture(t, root, 12, 11, 5)
	procFixture(t, root, 20, 1, 90)
	path := filepath.Join(root, "11", "stat")
	// #nosec G304 -- The stat file is inside the test-owned proc fixture.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// #nosec G703 -- The stat path is inside the test-owned proc fixture.
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), ") S 1 0", ") S 1 10", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	rss, err := residentTree(context.Background(), root, 10, 4096)
	if err != nil || rss != 8*4096 {
		t.Fatalf("orphaned group RSS %d: %v", rss, err)
	}
}
