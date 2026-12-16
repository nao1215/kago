//go:build windows

package fsutil

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// removeBudget bounds how long RemoveAll retries a deletion that failed
// because a file was in use: the bound Go's testing package uses for a
// test's temporary directory.
const removeBudget = 2 * time.Second

// firstRetry is the pause before the first retry; each later pause doubles,
// up to longestRetry.
const firstRetry = time.Millisecond

// longestRetry caps the pause between retries.
const longestRetry = 100 * time.Millisecond

// RemoveAll deletes path and everything in it, as os.RemoveAll does. While
// the deletion fails because a file or directory is still in use, as one is
// for a moment after the process that held it ended, it tries again for up
// to removeBudget and then returns the last error. Any other error returns
// at once.
func RemoveAll(path string) error {
	return removeAll(path, os.RemoveAll, removeBudget)
}

// removeAll is RemoveAll with the deletion and the budget given, for tests.
func removeAll(path string, remove func(string) error, budget time.Duration) error {
	deadline := time.Now().Add(budget)
	pause := firstRetry
	for {
		err := remove(path)
		if !inUse(err) || !time.Now().Add(pause).Before(deadline) {
			return err
		}
		wait := time.NewTimer(pause)
		<-wait.C
		pause = min(pause*2, longestRetry)
	}
}

// inUse reports whether err is Windows refusing to delete a file or
// directory another process still holds, the errors Go's testing package
// retries: a sharing violation, or access denied, which Windows also
// reports for a file whose deletion is pending.
func inUse(err error) bool {
	var errno windows.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == windows.ERROR_SHARING_VIOLATION || errno == windows.ERROR_ACCESS_DENIED
}
