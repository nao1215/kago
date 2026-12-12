//go:build windows

package cli

import (
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/windows"
)

// platformDriver returns the Windows driver, which sends real input to the
// one interactive desktop and so runs one scenario at a time.
func platformDriver(o platformOptions) (platform, error) {
	if o.displaySet {
		return platform{}, diag.Invocation.Errorf("--display selects a Linux display server; on Windows kago drives the interactive desktop")
	}
	if o.blockInput && !windows.Elevated() {
		return platform{}, diag.Invocation.Errorf("--block-input needs kago to run elevated (as administrator): Windows lets only an elevated process keep the keyboard and mouse from every application")
	}
	scale, err := windows.DisplayScale()
	if err != nil {
		return platform{}, diag.Platform.Errorf("reading the display scale: %w", err)
	}
	return platform{name: windows.Platform, factory: windows.Factory(windows.Options{BlockInput: o.blockInput}), serial: true, display: driver.DisplayWindows, scale: scale}, nil
}
