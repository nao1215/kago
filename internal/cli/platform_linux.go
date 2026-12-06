//go:build linux

package cli

import (
	"runtime"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linux"
)

// platformDriver returns the Linux baseline namespace and driver.
func platformDriver() (string, driver.Factory, error) {
	return linux.Platform, linux.New, unsupported(runtime.GOOS)
}
