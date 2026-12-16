//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"slices"

	"github.com/nao1215/kago/internal/diag"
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

// Scale is the display scale the session captures at: 100, or 200 on a
// HiDPI (Retina) display.
func (s *session) Scale() driver.Scale { return s.scale }

// pixels is the number of device pixels a point takes on each axis.
func (s *session) pixels() int { return int(s.scale.Or()) / 100 }

// checkScale returns the main display, read through the window server's
// guard, and fails once it left the scale the session started at:
// approved images, masks and the subject's size all assume that scale.
func (s *session) checkScale(ctx context.Context) (display, error) {
	type read struct {
		d   display
		err error
	}
	got, err := driver.Call(ctx, windowServer, func() read {
		d, err := mainDisplay()
		return read{d, err}
	})
	if err == nil {
		err = got.err
	}
	if err != nil {
		return got.d, diag.Platform.Errorf("reading the main display: %w", err)
	}
	if pixels, err := got.d.pixels(); err != nil {
		return got.d, diag.Platform.Errorf("%w", err)
	} else if pixels != s.pixels() {
		return got.d, diag.Platform.Errorf("the main display changed from %d to %d pixels a point during the run; kago compares images at the scale a run starts at", s.pixels(), pixels)
	}
	return got.d, nil
}

// pixels returns the whole number of device pixels a point of d takes on
// each axis. macOS backs every display mode, scaled ones too, at 1 or 2.
func (d display) pixels() (int, error) {
	n := int(math.Round(d.Scale))
	if n < 1 || math.Abs(d.Scale-float64(n)) > 1e-9 {
		return 0, fmt.Errorf("the main display has %g pixels a point; kago captures at a whole number of pixels a point", d.Scale)
	}
	return n, nil
}

// fit places w so its client area has the session's size, and waits until
// it does. The frame gets the title bar inset on top of the size. It returns
// the window as listed once it holds the size, and errLeftScreen once w is
// gone or off screen, such as a splash window that gave way.
func (s *session) fit(ctx context.Context, w appWindow) (appWindow, error) {
	screen, err := s.checkScale(ctx)
	if err != nil {
		return w, err
	}
	if want := s.frameFor(w); want.Max.X > screen.W || want.Max.Y > screen.H {
		return w, fmt.Errorf("a %dx%d client area with a %d point title bar at %v does not fit the %dx%d main display; macOS keeps windows on the screen, so choose a larger display mode", s.width, s.height, w.client.Min.Y-w.frame.Min.Y, frameOrigin, screen.W, screen.H)
	}
	f := fitter{list: s.listWindows, place: axPlace, want: s.frameFor, shown: s.stillShown}
	w, err = f.run(ctx, w)
	if errors.Is(err, errLeftScreen) {
		return w, err
	}
	if err != nil {
		return w, &driver.SizeError{Requested: [2]int{s.width, s.height}, Observed: [2]int{w.client.Dx(), w.client.Dy()}, Err: err}
	}
	return w, nil
}

// fitter places a window through the accessibility API and waits until the
// window server lists it with the frame want gives it.
type fitter struct {
	// list returns the windows as the window server lists them.
	list func(context.Context) ([]appWindow, error)
	// place asks the application to give the window a frame.
	place func(appWindow, image.Rectangle) error
	// want is the frame the window is to have.
	want func(appWindow) image.Rectangle
	// shown reports whether the window is still listed and shown.
	shown func(context.Context, appWindow) bool
}

// run places w and returns it as listed once it holds the frame, and
// errLeftScreen once w is gone or off screen.
func (f fitter) run(ctx context.Context, w appWindow) (appWindow, error) {
	var last image.Rectangle
	asked := false
	// busy is the last refusal of an application that could not answer
	// yet; the fit asks again until its deadline and then reports it.
	var busy error
	err := poll(ctx, func() (bool, error) {
		windows, err := f.list(ctx)
		if err != nil {
			return false, err
		}
		i := slices.IndexFunc(windows, func(l appWindow) bool { return l.id == w.id })
		if i < 0 || !windows[i].shown {
			return false, errLeftScreen
		}
		w = windows[i]
		want := f.want(w)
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
		err = f.place(w, want)
		if errors.Is(err, errAppBusy) {
			busy, asked = err, false
			return false, nil
		}
		if errors.Is(err, errWindowGone) && !f.shown(ctx, w) {
			return false, errLeftScreen
		}
		return false, err
	}, func(err error) error {
		if busy != nil {
			return fmt.Errorf("%w; the application last answered: %w", err, busy)
		}
		return err
	})
	return w, err
}

// frameFor is the frame at frameOrigin that gives w's client area the
// session's size under w's title bar.
func (s *session) frameFor(w appWindow) image.Rectangle {
	inset := w.client.Min.Y - w.frame.Min.Y
	return image.Rectangle{Min: frameOrigin, Max: frameOrigin.Add(image.Pt(s.width, s.height+inset))}
}

// errLeftScreen reports that the window fit was sizing is gone or off screen.
var errLeftScreen = errors.New("the window left the screen while kago sized it")
