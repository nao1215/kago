package kit

import (
	"errors"
	"fmt"

	"github.com/nao1215/kago/internal/gui"
)

// The errors of PointerPoints.
var (
	errNoCoordinates = errors.New("pointer action needs coordinates")
	errDragPoints    = errors.New("drag needs four coordinates")
	errWheelValues   = errors.New("wheel needs three values")
)

// PointerPoints returns the values of the pointer action in: an x and a y
// first, then the end of a drag or the notches of a wheel. A drag needs four
// values and a wheel three; the error names what is missing.
func PointerPoints(in gui.Input) ([]int, error) {
	p := in.Points
	switch {
	case len(p) < 2:
		return nil, errNoCoordinates
	case in.Kind == gui.Drag && len(p) != 4:
		return nil, errDragPoints
	case in.Kind == gui.Wheel && len(p) != 3:
		return nil, errWheelValues
	}
	return p, nil
}

// SelectsActive reports whether w selects the active window instead of the
// subject, which "" and subject select. Any other selection is an error.
func SelectsActive(w gui.Window) (bool, error) {
	switch w {
	case "", gui.Subject:
		return false, nil
	case gui.Active:
		return true, nil
	}
	return false, fmt.Errorf("unknown window selection %q", w)
}
