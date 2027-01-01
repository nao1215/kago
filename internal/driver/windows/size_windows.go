//go:build windows

package windows

import (
	"context"
	"fmt"
	"image"
	"unsafe"

	win "golang.org/x/sys/windows"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// monitorDPI returns the DPI of the monitor that shows clientOrigin, where
// kago places the subject. kago reads and sets window rectangles in the
// monitor's device pixels, whatever DPI a window reports.
// The process must be per-monitor DPI aware (New makes it so): a process
// that is not reads 96 for every monitor.
func monitorDPI() (int, error) {
	// A POINT goes by value: x in the low half, y in the high half.
	// #nosec G115 -- clientOrigin is a small positive point.
	monitor := value(procMonitorFromPoint, uintptr(uint32(clientOrigin.X))|uintptr(uint32(clientOrigin.Y))<<32, monitorPrimary)
	var x, y uint32
	// #nosec G103 -- GetDpiForMonitor writes the two values it is given.
	if code, _, _ := procGetDpiForMonitor.Call(monitor, effectiveDPI, uintptr(unsafe.Pointer(&x)), uintptr(unsafe.Pointer(&y))); code != 0 {
		return 0, fmt.Errorf("GetDpiForMonitor: HRESULT %#x", code)
	}
	if x == 0 {
		return 0, fmt.Errorf("GetDpiForMonitor reported 0 DPI")
	}
	return int(x), nil
}

// clientArea is the current subject rectangle in screen pixels.
func (s *session) clientArea() image.Rectangle {
	size := s.sel.size
	return image.Rectangle{Min: clientOrigin, Max: clientOrigin.Add(image.Pt(s.scale.Length(size[0]), s.scale.Length(size[1])))}
}

// fit places h so its client area starts at clientOrigin and has the
// session's size, and waits until it does. The frame comes from the
// window's styles; a window that draws its own frame, such as one that
// removes the non-client area, gets the difference corrected once its size
// stopped changing. The size is in the device pixels of the session's
// scale. It returns the client area in screen coordinates.
func (s *session) fit(ctx context.Context, h win.HWND) (image.Rectangle, error) {
	// The frame the window's own DPI gives. A window that reports 96 at
	// 125% lands with a thicker frame; slack and the correction cover it.
	dpi := value(procGetDpiForWindow, uintptr(h))
	want := s.clientArea()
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
	p := placement{want: want, outer: outer, slack: slack(s.scale, want, outer)}
	if err := place(h, p.outer); err != nil {
		if got, readErr := clientRect(h); readErr == nil {
			return got, s.sizeError(got, err)
		}
		return image.Rectangle{}, err
	}
	err := poll(ctx, func() (bool, error) {
		if steady, err := p.read(h); err != nil || !steady {
			return false, err
		}
		done, next := p.step()
		if next == nil {
			return done, nil
		}
		return false, place(h, *next)
	}, nil)
	if err != nil {
		err = fmt.Errorf("%w; the client area is %v in a frame of %v, kago last asked for the frame %v; window class %q, style %#x, extended style %#x, DPI %d", err, p.client, p.window, p.outer, className(h), style, exStyle, dpi)
		return p.client, s.sizeError(p.client, err)
	}
	return p.client, nil
}

// sizeError reports logical sizes for both launch and explicit requests.
func (s *session) sizeError(client image.Rectangle, err error) error {
	return &gui.SizeError{Requested: s.sel.size, Observed: [2]int{s.scale.Logical(client.Dx()), s.scale.Logical(client.Dy())}, Err: err}
}

// placement tracks fit's requests. SetWindowPos with SWP_ASYNCWINDOWPOS
// returns before the window's thread applies the request, and that thread
// applies its requests in order. Until the window's rectangle is the one
// last requested, the client area is the one before the request, so fit
// neither accepts nor corrects it: a correction computed from it would land
// after the request and move a window that was already in place.
type placement struct {
	// want is the client area fit waits for; outer the frame last requested.
	want, outer image.Rectangle
	// slack is how far, in device pixels, an edge of a landed request may
	// lie from the one requested; see slack.
	slack int
	// client and window are the client area and frame of the latest
	// read, the last ones those of the read before.
	client, window, lastClient, lastWindow image.Rectangle
}

// read stores the frame and the client area of h. It reports false when a
// request landed between the two reads, which then do not belong together.
func (p *placement) read(h win.HWND) (bool, error) {
	before, err := windowRect(h)
	if err != nil {
		return false, err
	}
	if p.client, err = clientRect(h); err != nil {
		return false, err
	}
	if p.window, err = windowRect(h); err != nil {
		return false, err
	}
	return p.window == before, nil
}

// step decides on what was read: done once the last request landed with
// the wanted client area; otherwise next is a frame to request, or nil to
// wait.
func (p *placement) step() (done bool, next *image.Rectangle) {
	defer func() { p.lastClient, p.lastWindow = p.client, p.window }()
	if p.window != p.outer && p.window == p.lastWindow && within(p.window, p.outer, p.slack) {
		// The request landed with another frame than the window's DPI gives.
		p.outer = p.window
	}
	switch {
	case p.window != p.outer:
		// The request is on its way, or the application moved the window
		// afterwards; repeat the same request once the frame held still.
		if p.window == p.lastWindow {
			return false, &p.outer
		}
	case p.client == p.want:
		return true, nil
	case p.client == p.lastClient:
		// The window drew a frame other than its styles say; shift the
		// frame by the difference once the client area held for one interval.
		p.outer = image.Rectangle{Min: p.outer.Min.Add(p.want.Min.Sub(p.client.Min)), Max: p.outer.Max.Add(p.want.Max.Sub(p.client.Max))}
		return false, &p.outer
	}
	return false, nil
}

// slack is how far an edge of a landed frame may lie from outer, the frame
// computed for the client area want at the window's DPI, for fit to take
// it as landed. On the 125% runner (crossplatform run 48936902287), windows
// reporting 96 DPI landed with borders 1.25 times those AdjustWindowRectEx
// gave (10, 39 and 10 for 8, 31 and 8) and the left edge one pixel to the
// right: wxPython kept the frame's size, so the client area shrank to
// 796x590, and Tk kept its 800x600 client area, so the frame grew 5 to the
// right and 10 down. slack is that pixel plus the growth of the frame's
// larger total thickness at scale; at 100% it is zero, where frames landed
// as requested.
func slack(scale driver.Scale, want, outer image.Rectangle) int {
	growth := int(scale.Or()) - int(driver.Unscaled)
	if growth <= 0 {
		return 0
	}
	frame := max(outer.Dx()-want.Dx(), outer.Dy()-want.Dy())
	return (growth+99)/100 + (frame*growth+99)/100
}

// within reports whether every edge of a lies at most slack from b's.
func within(a, b image.Rectangle, slack int) bool {
	near := func(x, y int) bool { return x-y <= slack && y-x <= slack }
	return near(a.Min.X, b.Min.X) && near(a.Min.Y, b.Min.Y) && near(a.Max.X, b.Max.X) && near(a.Max.Y, b.Max.Y)
}

// windowLong reads the window value at index, such as its styles.
func windowLong(h win.HWND, index int) uintptr {
	// A negative index reaches the function sign-extended, as an int does.
	return value(procGetWindowLongPtrW, uintptr(h), uintptr(index))
}

// windowRect returns the frame of h in screen coordinates, in the
// coordinates SetWindowPos takes.
func windowRect(h win.HWND) (image.Rectangle, error) {
	var r win.Rect
	// #nosec G103 -- GetWindowRect writes the RECT it is given.
	if err := check(procGetWindowRect, uintptr(h), uintptr(unsafe.Pointer(&r))); err != nil {
		return image.Rectangle{}, err
	}
	return image.Rect(int(r.Left), int(r.Top), int(r.Right), int(r.Bottom)), nil
}

// place moves and sizes the frame of h without activating it or changing
// the z order. The request is posted to the window's thread, so a busy
// application cannot hold kago.
func place(h win.HWND, outer image.Rectangle) error {
	return check(procSetWindowPos, uintptr(h), 0, uintptr(outer.Min.X), uintptr(outer.Min.Y), uintptr(outer.Dx()), uintptr(outer.Dy()), positionNoZOrder|positionNoActive|positionNoOwnerZ|positionAsync)
}
