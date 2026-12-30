//go:build windows

package platform

import (
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver/windows"
	"github.com/nao1215/kago/internal/gui"
)

// Select returns the Windows driver, which sends real input to the
// one interactive desktop and so runs one scenario at a time.
func Select(o Options) (Selected, error) {
	if o.DisplaySet {
		return Selected{}, diag.Invocation.Errorf("--display selects a Linux display server; on Windows kago drives the interactive desktop")
	}
	if o.BlockInput && !windows.Elevated() {
		return Selected{}, diag.Invocation.Errorf("--block-input needs kago to run elevated (as administrator): Windows lets only an elevated process keep the keyboard and mouse from every application")
	}
	return Selected{Name: windows.Platform, Factory: windows.Factory(windows.Options{BlockInput: o.BlockInput}), Serial: true, Display: gui.DisplayWindows}, nil
}
