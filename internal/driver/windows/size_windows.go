//go:build windows

package windows

import (
	"context"
	"fmt"
	"image"
	"unsafe"

	"github.com/nao1215/kago/internal/driver"
	win "golang.org/x/sys/windows"
)

// baseDPI is 100% scale. kago compares images pixel for pixel, so a window
// at another scale would need baselines of its own.
const baseDPI = 96

// fit places h so its client area starts at clientOrigin and has the
// session's size, and waits until it does. The frame comes from the
// window's styles; a window that draws its own frame, such as one that
// removes the non-client area, gets the difference corrected once its size
// stopped changing. It returns the client area in screen coordinates.
func (s *session) fit(ctx context.Context, h win.HWND) (image.Rectangle, error) {
	dpi := value(procGetDpiForWindow, uintptr(h))
	if dpi != baseDPI {
		return image.Rectangle{}, fmt.Errorf("window %#x runs at %d DPI; kago compares images at 100%% scale (%d DPI), so set the display scale to 100%%", h, dpi, baseDPI)
	}
	want := image.Rectangle{Min: clientOrigin, Max: clientOrigin.Add(image.Pt(s.width, s.height))}
	style, exStyle := windowLong(h, styleIndex), windowLong(h, exStyleIndex)
	menu := value(procGetMenu, uintptr(h))
	// #nosec G115 -- Screen coordinates are 32-bit.
	frame := win.Rect{Left: int32(want.Min.X), Top: int32(want.Min.Y), Right: int32(want.Max.X), Bottom: int32(want.Max.Y)}
	hasMenu := uintptr(0)
	if menu != 0 {
		hasMenu = 1
	}
	// #nosec G103 -- AdjustWindowRectExForDpi updates the RECT it is given.
	if err := check(procAdjustWindowRectExForDpi, uintptr(unsafe.Pointer(&frame)), style&0xffffffff, hasMenu, exStyle&0xffffffff, dpi); err != nil {
		return image.Rectangle{}, err
	}
	outer := image.Rect(int(frame.Left), int(frame.Top), int(frame.Right), int(frame.Bottom))
	if err := place(h, outer); err != nil {
		return image.Rectangle{}, err
	}
	var got, last image.Rectangle
	err := poll(ctx, func() (bool, error) {
		var err error
		if got, err = clientRect(h); err != nil {
			return false, err
		}
		if got == want {
			return true, nil
		}
		// The window applies a placement on its own thread; correct only a
		// result that held for one interval.
		if got == last {
			outer = image.Rectangle{Min: outer.Min.Add(want.Min.Sub(got.Min)), Max: outer.Max.Add(want.Max.Sub(got.Max))}
			if err := place(h, outer); err != nil {
				return false, err
			}
		}
		last = got
		return false, nil
	}, nil)
	if err != nil {
		return got, &driver.SizeError{Requested: [2]int{s.width, s.height}, Observed: [2]int{got.Dx(), got.Dy()}, Err: err}
	}
	return got, nil
}

// windowLong reads the window value at index, such as its styles.
func windowLong(h win.HWND, index int) uintptr {
	// A negative index reaches the function sign-extended, as an int does.
	return value(procGetWindowLongPtrW, uintptr(h), uintptr(index))
}

// place moves and sizes the frame of h without activating it or changing
// the z order. The request is posted to the window's thread, so a busy
// application cannot hold kago.
func place(h win.HWND, outer image.Rectangle) error {
	return check(procSetWindowPos, uintptr(h), 0, uintptr(outer.Min.X), uintptr(outer.Min.Y), uintptr(outer.Dx()), uintptr(outer.Dy()), positionNoZOrder|positionNoActive|positionNoOwnerZ|positionAsync)
}
