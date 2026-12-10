//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"image"
	"slices"

	"github.com/nao1215/kago/internal/driver"
)

// frameOrigin is where kago places the subject's frame: clear of the menu
// bar, which is at most 40 points high on a display with a notch.
var frameOrigin = image.Pt(40, 60)

// display is the main display.
type display struct {
	// W is the width in points.
	W int
	// H is the height in points.
	H int
	// Scale is the number of pixels a point takes on each axis.
	Scale float64
}

// fit places w so its client area has the session's size, and waits until
// it does. The frame gets the title bar inset on top of the size. It returns
// the window as listed once it holds the size, and errLeftScreen once w is
// gone or off screen, such as a splash window that gave way.
func (s *session) fit(ctx context.Context, w appWindow) (appWindow, error) {
	screen := mainDisplay()
	if screen.Scale != 1 {
		return w, fmt.Errorf("the main display has scale %g; kago compares images at scale 1, so use a display mode without HiDPI (Retina)", screen.Scale)
	}
	if want := s.frameFor(w); want.Max.X > screen.W || want.Max.Y > screen.H {
		return w, fmt.Errorf("a %dx%d client area with a %d point title bar at %v does not fit the %dx%d main display; macOS keeps windows on the screen, so choose a larger display mode", s.width, s.height, w.client.Min.Y-w.frame.Min.Y, frameOrigin, screen.W, screen.H)
	}
	var last image.Rectangle
	asked := false
	// busy is the last refusal of an application that could not answer
	// yet; the fit asks again until its deadline and then reports it.
	var busy error
	err := poll(ctx, func() (bool, error) {
		windows, err := s.listWindows(ctx)
		if err != nil {
			return false, err
		}
		i := slices.IndexFunc(windows, func(l appWindow) bool { return l.id == w.id })
		if i < 0 || !windows[i].shown {
			return false, errLeftScreen
		}
		w = windows[i]
		want := s.frameFor(w)
		if w.frame == want {
			return true, nil
		}
		// The application applies a new frame on its own thread; ask
		// again only for a result that held for one interval.
		if asked && w.frame != last {
			last = w.frame
			return false, nil
		}
		asked, last = true, w.frame
		to := cgRect{Origin: cgPoint{X: float64(want.Min.X), Y: float64(want.Min.Y)}, Size: cgSize{W: float64(want.Dx()), H: float64(want.Dy())}}
		err = axPlace(w, to)
		if errors.Is(err, errWindowGone) && !s.stillShown(ctx, w) {
			return false, errLeftScreen
		}
		if refused := (*frameRefused)(nil); errors.As(err, &refused) && refused.busy() {
			busy, asked = err, false
			return false, nil
		}
		return false, err
	}, func(err error) error {
		if busy != nil {
			return fmt.Errorf("%w; the application last answered: %w", err, busy)
		}
		return err
	})
	if errors.Is(err, errLeftScreen) {
		return w, err
	}
	if err != nil {
		return w, &driver.SizeError{Requested: [2]int{s.width, s.height}, Observed: [2]int{w.client.Dx(), w.client.Dy()}, Err: err}
	}
	return w, nil
}

// frameFor is the frame at frameOrigin that gives w's client area the
// session's size under w's title bar.
func (s *session) frameFor(w appWindow) image.Rectangle {
	inset := w.client.Min.Y - w.frame.Min.Y
	return image.Rectangle{Min: frameOrigin, Max: frameOrigin.Add(image.Pt(s.width, s.height+inset))}
}

// errLeftScreen reports that the window fit was sizing is gone or off screen.
var errLeftScreen = errors.New("the window left the screen while kago sized it")
