//go:build darwin

package cli

import (
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/macos"
)

// platformDriver returns the macOS driver, which sends real input to the
// one desktop and so runs one scenario at a time.
func platformDriver(o platformOptions) (platform, error) {
	if o.displaySet {
		return platform{}, diag.Invocation.Errorf("--display selects a Linux display server; on macOS kago drives the desktop of the logged-in user")
	}
	if o.blockInput {
		return platform{}, diag.Invocation.Errorf("--block-input applies to the Windows driver")
	}
	return platform{name: macos.Platform, factory: macos.Factory(), serial: true, display: driver.DisplayMacOS}, nil
}
