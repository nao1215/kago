//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"image"
	"testing"
	"time"
)

// TestDisplayPixels takes the backing scales macOS uses and refuses a
// fractional one, which kago cannot convert points to.
func TestDisplayPixels(t *testing.T) {
	for _, c := range []struct {
		scale float64
		want  int
		ok    bool
	}{{1, 1, true}, {2, 2, true}, {1.5, 0, false}, {0, 0, false}} {
		got, err := display{W: 1440, H: 900, Scale: c.scale}.pixels()
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("scale %g: %d, %v", c.scale, got, err)
		}
	}
}

// TestImageOptions asks for every backing pixel at 2 and for one pixel a
// point at 1, on any display.
func TestImageOptions(t *testing.T) {
	if got := imageOptions(1); got != ignoreFraming|nominalResolution {
		t.Errorf("1x: %#x", got)
	}
	if got := imageOptions(2); got != ignoreFraming|bestResolution {
		t.Errorf("2x: %#x", got)
	}
}

// fakeScreen is a window server listing one window and an application that
// takes a frame once its accessibility element is found.
type fakeScreen struct {
	window appWindow
	// listed is false once the window is no longer listed at all.
	listed bool
	// gone is how many place requests fail before one is applied, as while
	// the application does not list the window to accessibility; every
	// request fails while it is negative.
	gone int
	// listErr is returned by the listing after the first place request.
	listErr error
	places  int
}

func (f *fakeScreen) list(context.Context) ([]appWindow, error) {
	if f.places > 0 && f.listErr != nil {
		return nil, f.listErr
	}
	if !f.listed {
		return nil, nil
	}
	return []appWindow{f.window}, nil
}

func (f *fakeScreen) place(w appWindow, want image.Rectangle) error {
	f.places++
	if f.gone != 0 {
		f.gone--
		return fmt.Errorf("process %d does not list window %d to accessibility: %w", w.pid, w.id, errWindowGone)
	}
	f.window.frame, f.window.client = want, want
	return nil
}

var fitTo = image.Rect(40, 60, 1320, 860)

func (f *fakeScreen) fitter() fitter {
	return fitter{list: f.list, place: f.place, want: func(appWindow) image.Rectangle { return fitTo }}
}

func newFakeScreen() *fakeScreen {
	frame := image.Rect(240, 90, 1680, 1010)
	return &fakeScreen{window: appWindow{id: 42, pid: 9653, shown: true, frame: frame, client: frame, measured: true}, listed: true}
}

// TestFitterAsksAgainWhileAccessibilityDoesNotListAShownWindow: the window
// server lists the window as shown while the accessibility API does not list
// it for a moment; the fit places it once accessibility lists it again.
func TestFitterAsksAgainWhileAccessibilityDoesNotListAShownWindow(t *testing.T) {
	screen := newFakeScreen()
	screen.gone = 2
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	w, err := screen.fitter().run(ctx, screen.window)
	if err != nil {
		t.Fatalf("fit: %v", err)
	}
	if w.frame != fitTo || screen.places != 3 {
		t.Fatalf("frame %v after %d place requests, want %v after 3", w.frame, screen.places, fitTo)
	}
}

// TestFitterLooksAgainForAWindowThatLeft: a window accessibility does not
// list and the window server no longer lists, or lists off screen, as a
// splash window that closed, sends discovery back to look again.
func TestFitterLooksAgainForAWindowThatLeft(t *testing.T) {
	for _, c := range []struct {
		name   string
		listed bool
	}{{"absent", false}, {"hidden", true}} {
		t.Run(c.name, func(t *testing.T) {
			screen := newFakeScreen()
			screen.gone = 1
			f := screen.fitter()
			place := f.place
			f.place = func(w appWindow, want image.Rectangle) error {
				err := place(w, want)
				screen.listed, screen.window.shown = c.listed, false
				return err
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if _, err := f.run(ctx, screen.window); !errors.Is(err, errLeftScreen) {
				t.Fatalf("fit: %v, want errLeftScreen", err)
			}
		})
	}
}

// TestFitterReportsTheLastRefusalAtTheDeadline: a shown window accessibility
// never lists fails at the deadline with the last refusal, whether the poll
// or the listing sees the deadline first.
func TestFitterReportsTheLastRefusalAtTheDeadline(t *testing.T) {
	for _, c := range []struct {
		name    string
		listErr error
	}{{"poll", nil}, {"listing", context.DeadlineExceeded}} {
		t.Run(c.name, func(t *testing.T) {
			screen := newFakeScreen()
			screen.gone, screen.listErr = -1, c.listErr
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()
			_, err := screen.fitter().run(ctx, screen.window)
			if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, errWindowGone) {
				t.Fatalf("fit: %v, want the deadline and the last refusal", err)
			}
		})
	}
}

func TestResizeUsesTitleBarAndReportsRefusal(t *testing.T) {
	screen := newFakeScreen()
	screen.window.client.Min.Y += 28
	s := &session{sel: selection{size: [2]int{420, 300}}, scale: 200}
	f := screen.fitter()
	f.want = s.frameFor
	refusal := &frameRefused{window: screen.window.id, sized: -25206}
	f.place = func(_ appWindow, want image.Rectangle) error {
		if want.Min != frameOrigin || want.Size() != image.Pt(420, 328) {
			t.Fatalf("frame %v", want)
		}
		return refusal
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	got, err := f.run(ctx, screen.window)
	if !errors.Is(err, refusal) || got.client != screen.window.client {
		t.Fatalf("window %+v, error %v", got, err)
	}
}
