//go:build linux

package platform

import (
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver/linux"
	"github.com/nao1215/kago/internal/driver/wayland"
	"github.com/nao1215/kago/internal/gui"
)

// displayWayland is the --display value that drives a Wayland compositor.
const displayWayland = "wayland"

// Select returns the baseline namespace and driver of the Linux
// display server o names.
func Select(o Options) (Selected, error) {
	if o.BlockInput {
		return Selected{}, diag.Invocation.Errorf("--block-input applies to the Windows driver; the Linux drivers run the application on a private display that receives no other input")
	}
	switch o.Display {
	case DisplayX11:
		return Selected{Name: linux.Platform, Factory: linux.New, Display: gui.DisplayX11}, nil
	case displayWayland:
		return Selected{Name: wayland.Platform, Factory: wayland.New, Display: gui.DisplayWayland}, nil
	default:
		return Selected{}, diag.Invocation.Errorf("unknown --display %q (want %s or %s)", o.Display, DisplayX11, displayWayland)
	}
}
