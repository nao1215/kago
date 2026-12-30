//go:build darwin

package platform

import (
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver/macos"
	"github.com/nao1215/kago/internal/gui"
)

// Select returns the macOS driver, which sends real input to the
// one desktop and so runs one scenario at a time.
func Select(o Options) (Selected, error) {
	if o.DisplaySet {
		return Selected{}, diag.Invocation.Errorf("--display selects a Linux display server; on macOS kago drives the desktop of the logged-in user")
	}
	if o.BlockInput {
		return Selected{}, diag.Invocation.Errorf("--block-input applies to the Windows driver")
	}
	return Selected{Name: macos.Platform, Factory: macos.New, Serial: true, Display: gui.DisplayMacOS}, nil
}
