package kit

import (
	"fmt"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// NoOtherWindow is the error of a selection of the active window that
// ended with the application: it exited without showing a window other
// than the subject. exit is its exit status, nil when unknown.
func NoOtherWindow(exit error) error {
	return driver.Exited(fmt.Sprintf("window: %s: application exited without a window other than the subject", gui.Active), exit)
}

// Resize invalidates previous placements so the normal target lookup fits
// even an already sized subject. On failure, keep the last confirmed size
// and avoid retrying the rejected placement during a debug capture.
func Resize[ID comparable](size *[2]int, sized *map[ID]bool, width, height int, fit func() error) error {
	if err := gui.CheckSize(width, height); err != nil {
		return err
	}
	previous, placements := *size, *sized
	*size, *sized = [2]int{width, height}, make(map[ID]bool)
	if err := fit(); err != nil {
		*size, *sized = previous, placements
		return err
	}
	return nil
}
