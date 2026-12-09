//go:build linux

package cli

import (
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linux"
	"github.com/nao1215/kago/internal/driver/wayland"
)

// platformDriver returns the baseline namespace and driver of the Linux
// display server o names.
func platformDriver(o platformOptions) (platform, error) {
	if o.blockInput {
		return platform{}, diag.Invocation.Errorf("--block-input applies to the Windows driver; the Linux drivers run the application on a private display that receives no other input")
	}
	switch o.display {
	case displayX11:
		return platform{name: linux.Platform, factory: linux.New, display: driver.DisplayX11}, nil
	case displayWayland:
		return platform{name: wayland.Platform, factory: wayland.New, display: driver.DisplayWayland}, nil
	default:
		return platform{}, diag.Invocation.Errorf("unknown --display %q (want %s or %s)", o.display, displayX11, displayWayland)
	}
}
