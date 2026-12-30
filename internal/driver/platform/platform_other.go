//go:build !linux && !windows && !darwin

package platform

import (
	"runtime"

	"github.com/nao1215/kago/internal/diag"
)

// Select reports that this operating system has no driver.
func Select(Options) (Selected, error) {
	return Selected{}, diag.Platform.Errorf("kago run supports Linux, Windows and macOS so far; %s is not supported yet", runtime.GOOS)
}
