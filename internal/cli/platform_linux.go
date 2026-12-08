//go:build linux

package cli

import (
	"runtime"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linux"
	"github.com/nao1215/kago/internal/driver/wayland"
)

// platformDriver returns the baseline namespace and driver of the Linux
// display server display names.
func platformDriver(display string) (string, driver.Factory, error) {
	if err := unsupported(runtime.GOOS); err != nil {
		return "", nil, err
	}
	switch display {
	case displayX11:
		return linux.Platform, linux.New, nil
	case displayWayland:
		return wayland.Platform, wayland.New, nil
	default:
		return "", nil, diag.Invocation.Errorf("unknown --display %q (want %s or %s)", display, displayX11, displayWayland)
	}
}
