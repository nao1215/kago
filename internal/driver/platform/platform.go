// Package platform selects the driver of the system kago runs on. It is the
// only package that imports the drivers, and each of its files that does
// builds only for the driver's system.
package platform

import (
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// DisplayX11 is the --display value that drives an X11 server, the default
// on Linux.
const DisplayX11 = "x11"

// Options are the run options that select and configure a driver.
type Options struct {
	// Display is --display.
	Display string
	// DisplaySet reports that the command line gave --display.
	DisplaySet bool
	// BlockInput is --block-input.
	BlockInput bool
}

// Selected is the driver a run uses.
type Selected struct {
	// Name is the baseline namespace of the driver's approved images.
	Name string
	// Factory starts the driver of each scenario.
	Factory driver.Factory
	// Serial reports a driver that drives one shared desktop, one scenario at a time.
	Serial bool
	// Display is the key of the driver's values in a spec's vars.
	Display gui.Display
}
