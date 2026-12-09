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

// display is the main display as the bridge reports it.
type display struct {
	// W is the width in points.
	W int `json:"w"`
	// H is the height in points.
	H int `json:"h"`
	// Scale is the number of pixels a point takes on each axis.
	Scale float64 `json:"scale"`
}

// fit places w so its client area has the session's size, and waits until
// it does. The frame gets the title bar inset on top of the size. It returns
// the window as listed once it holds the size, and errLeftScreen once w is
// gone or off screen, such as a splash window that gave way.
func (s *session) fit(ctx context.Context, w appWindow) (appWindow, error) {
	var screen display
	if err := s.bridge.call(ctx, "display", nil, &screen); err != nil {
		return w, err
	}
	if screen.Scale != 1 {
		return w, fmt.Errorf("the main display has scale %g; kago compares images at scale 1, so use a display mode without HiDPI (Retina)", screen.Scale)
	}
	inset := w.client.Min.Y - w.frame.Min.Y
	want := image.Rectangle{Min: frameOrigin, Max: frameOrigin.Add(image.Pt(s.width, s.height+inset))}
	if want.Max.X > screen.W || want.Max.Y > screen.H {
		return w, fmt.Errorf("a %dx%d client area with a %d point title bar at %v does not fit the %dx%d main display; macOS keeps windows on the screen, so choose a larger display mode", s.width, s.height, inset, frameOrigin, screen.W, screen.H)
	}
	from, last := w.frame, image.Rectangle{}
	asked := false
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
		if w.frame == want {
			return true, nil
		}
		// The application applies a new frame on its own thread; ask
		// again only for a result that held for one interval.
		if asked && w.frame != last {
			last = w.frame
			return false, nil
		}
		asked, last, from = true, w.frame, w.frame
		var placed bool
		err = s.bridge.call(ctx, "place", map[string]any{"pid": w.pid, "from": frameJSON(from), "to": frameJSON(want)}, &placed)
		if err != nil && ctx.Err() == nil && !s.stillShown(ctx, w) {
			// The window, or its process, went away during the request.
			return false, errLeftScreen
		}
		return false, err
	}, nil)
	if errors.Is(err, errLeftScreen) {
		return w, err
	}
	if err != nil {
		return w, &driver.SizeError{Requested: [2]int{s.width, s.height}, Observed: [2]int{w.client.Dx(), w.client.Dy()}, Err: err}
	}
	return w, nil
}

// errLeftScreen reports that the window fit was sizing is gone or off screen.
var errLeftScreen = errors.New("the window left the screen while kago sized it")

// frameJSON is r as the bridge takes a frame.
func frameJSON(r image.Rectangle) map[string]int {
	return map[string]int{"x": r.Min.X, "y": r.Min.Y, "w": r.Dx(), "h": r.Dy()}
}
