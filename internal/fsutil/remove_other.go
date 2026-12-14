//go:build !windows

package fsutil

import "os"

// RemoveAll deletes path and everything in it, as os.RemoveAll does. Only
// Windows retries; elsewhere a failure is returned at once.
func RemoveAll(path string) error {
	return os.RemoveAll(path)
}
