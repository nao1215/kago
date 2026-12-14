//go:build windows

package fsutil

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/nao1215/kago/internal/process"
)

// holdDirectory starts a process whose working directory is dir, which
// keeps Windows from deleting dir until the process ends. A process holds
// its working directory from its creation, so it holds dir once Start
// returned.
func holdDirectory(t *testing.T, dir string) *process.Child {
	t.Helper()
	var out bytes.Buffer
	child, err := process.Start(context.Background(), "powershell", []string{"-NoProfile", "-Command", "Start-Sleep -Seconds 60"}, os.Environ(), dir, &out)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// A child killed by the test reports its end as an error.
		if _, _, err := child.Stop(); err != nil {
			t.Log(err)
		}
	})
	return child
}

// TestRemoveAllWindowsWaitsForAProcessToLetGo checks that a directory a
// process still uses as its working directory is deleted once the process
// ends during the same call.
func TestRemoveAllWindowsWaitsForAProcessToLetGo(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "held")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	child := holdDirectory(t, dir)
	if err := os.Remove(dir); !inUse(err) {
		t.Fatalf("deleting a held directory gave %v; the test needs a directory in use", err)
	}
	release := time.AfterFunc(300*time.Millisecond, func() {
		if _, _, err := child.Stop(); err != nil {
			t.Log(err)
		}
	})
	defer release.Stop()
	if err := RemoveAll(dir); err != nil {
		t.Fatalf("RemoveAll %v, want the directory deleted once the process ended", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory remains: %v", err)
	}
}

// TestRemoveAllWindowsGivesUpAfterTheBudget checks that a directory that
// stays in use fails with the sharing violation once the budget passed.
func TestRemoveAllWindowsGivesUpAfterTheBudget(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "held")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	holdDirectory(t, dir)
	const budget = 300 * time.Millisecond
	start := time.Now()
	err := removeAll(dir, os.RemoveAll, budget)
	elapsed := time.Since(start)
	if !inUse(err) {
		t.Fatalf("removeAll %v, want the directory in use", err)
	}
	if elapsed < budget/2 || elapsed > budget+time.Second {
		t.Fatalf("removeAll gave up after %v, want about %v", elapsed, budget)
	}
}

// TestRemoveAllWindowsReturnsOtherErrorsAtOnce checks that an error other
// than a file in use is not retried.
func TestRemoveAllWindowsReturnsOtherErrorsAtOnce(t *testing.T) {
	calls := 0
	failure := &os.PathError{Op: "unlinkat", Path: "x", Err: windows.ERROR_PATH_NOT_FOUND}
	err := removeAll("x", func(string) error {
		calls++
		return failure
	}, time.Minute)
	if !errors.Is(err, failure) || calls != 1 {
		t.Fatalf("removeAll %v after %d calls, want the error at once", err, calls)
	}
}

// TestInUseWindows checks which errors count as a file in use.
func TestInUseWindows(t *testing.T) {
	for _, test := range []struct {
		err  error
		want bool
	}{
		{&os.PathError{Op: "unlinkat", Path: "x", Err: windows.ERROR_SHARING_VIOLATION}, true},
		{&os.PathError{Op: "unlinkat", Path: "x", Err: windows.ERROR_ACCESS_DENIED}, true},
		{&os.PathError{Op: "unlinkat", Path: "x", Err: windows.ERROR_PATH_NOT_FOUND}, false},
		{errors.New("other"), false},
		{nil, false},
	} {
		if got := inUse(test.err); got != test.want {
			t.Errorf("inUse(%v) = %t, want %t", test.err, got, test.want)
		}
	}
}
