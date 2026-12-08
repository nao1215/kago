//go:build !linux

package cli

import (
	"runtime"

	"github.com/nao1215/kago/internal/driver"
)

// platformDriver reports that this operating system has no driver yet.
func platformDriver(string) (string, driver.Factory, error) {
	return "", nil, unsupported(runtime.GOOS)
}
