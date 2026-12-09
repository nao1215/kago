//go:build !linux && !windows && !darwin

package cli

import (
	"runtime"

	"github.com/nao1215/kago/internal/diag"
)

// platformDriver reports that this operating system has no driver.
func platformDriver(platformOptions) (platform, error) {
	return platform{}, diag.Platform.Errorf("kago run supports Linux, Windows and macOS so far; %s is not supported yet", runtime.GOOS)
}
