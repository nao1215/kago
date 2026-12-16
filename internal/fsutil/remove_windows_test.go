//go:build windows

package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// holdDirectory opens dir without sharing deletion, as a process that
// opened the directory that way does, and returns the function that closes
// the handle. Windows refuses to delete dir while the handle is open.
func holdDirectory(t *testing.T, dir string) func() {
	t.Helper()
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			if err := windows.CloseHandle(handle); err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(release)
	return release
}

// TestRemoveAllWindowsWaitsForAHandleToClose checks that a directory held
// open without delete sharing is deleted once the handle closes during the
// same call.
func TestRemoveAllWindowsWaitsForAHandleToClose(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "held")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	release := holdDirectory(t, dir)
	if err := os.Remove(dir); !inUse(err) {
		t.Fatalf("deleting a held directory gave %v; the test needs a directory in use", err)
	}
	timer := time.AfterFunc(300*time.Millisecond, release)
	defer timer.Stop()
	if err := RemoveAll(dir); err != nil {
		t.Fatalf("RemoveAll %v, want the directory deleted once the handle closed", err)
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
	if err := os.Remove(dir); !inUse(err) {
		t.Fatalf("deleting a held directory gave %v; the test needs a directory in use", err)
	}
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
