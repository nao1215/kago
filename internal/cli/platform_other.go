//go:build !linux && !windows && !darwin

package cli

import "runtime"

// platformDriver reports that this operating system has no driver yet.
func platformDriver(platformOptions) (platform, error) {
	return platform{}, unsupported(runtime.GOOS)
}
