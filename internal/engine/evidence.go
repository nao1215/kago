package engine

import (
	"image"
	"path/filepath"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/flight"
)

// evidence is what a scenario leaves for a failed or debugged step: the
// flight recording, the scenario's artifacts directory, where each step
// started, and the driver's state.
type evidence struct {
	*flight.Recorder
	// dir is the scenario's artifacts directory.
	dir string
	// scenario names dir in the report, which links relative to the
	// artifacts directory of the run.
	scenario string
	// stepStart marks the start of the preceding step in the flight recording.
	stepStart time.Time
	// marks are where each step started in the application's output.
	marks []outputMark
	// inspector is the device when it reports its state.
	inspector driver.Inspector
}

// path is the file name in the scenario's artifacts directory.
func (v *evidence) path(name string) string { return filepath.Join(v.dir, name) }

// link is the file name as the report links it.
func (v *evidence) link(name ...string) string {
	return filepath.Join(append([]string{v.scenario}, name...)...)
}

// save writes img as the named artifact and sets target to its link.
func (v *evidence) save(name string, img *image.RGBA, target *string) error {
	if err := savePNG(v.path(name), img); err != nil {
		return err
	}
	*target = v.link(name)
	return nil
}
