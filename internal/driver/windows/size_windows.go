//go:build windows

package windows

import (
	"os"
	"context"
	"fmt"
	"image"
	"unsafe"

	"github.com/nao1215/kago/internal/driver"
	win "golang.org/x/sys/windows"
)

// baseDPI is 100% scale.
const baseDPI = 96

// DisplayScale returns the scale of the monitor that shows clientOrigin,
// where kago places the subject. A window there has its client area in the
// monitor's device pixels: an application that scales itself draws at the
// monitor's DPI, and Windows stretches one that does not.
func DisplayScale() (driver.Scale, error) {
	// Physical pixels everywhere: a process that is not DPI aware reads 96 for every monitor.
	// The call fails when the process already chose an awareness, which is fine.
	value(procSetProcessDpiAwarenessContext, awarenessPerMonV2)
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
	// #nosec G115 -- A DPI is far below the range of int.
	return driver.Scale((int(x)*100 + baseDPI/2) / baseDPI), nil
}

// fit places h so its client area starts at clientOrigin and has the
// session's size, and waits until it does. The frame comes from the
// window's styles; a window that draws its own frame, such as one that
// removes the non-client area, gets the difference corrected once its size
// stopped changing. The size is in the device pixels of the session's
// scale. It returns the client area in screen coordinates.
func (s *session) fit(ctx context.Context, h win.HWND) (image.Rectangle, error) {
	// The frame the window's own DPI gives: a window that is not DPI aware
	// reports 96, and the correction below covers its stretched frame.
	dpi := value(procGetDpiForWindow, uintptr(h))
	want := image.Rectangle{Min: clientOrigin, Max: clientOrigin.Add(image.Pt(s.scale.Length(s.width), s.scale.Length(s.height)))}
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
	p := placement{want: want, outer: outer, slack: 0}
	fmt.Fprintf(os.Stderr, "PROBE fit hwnd=%#x windowDPI=%d scale=%d want=%v outer=%v\n", h, dpi, s.scale, want, outer)
	if err := place(h, p.outer); err != nil {
		return image.Rectangle{}, err
	}
	err := poll(ctx, func() (bool, error) {
		if steady, err := p.read(h); err != nil || !steady {
			return false, err
		}
		fmt.Fprintf(os.Stderr, "PROBE read hwnd=%#x client=%v window=%v outer=%v dpi=%d\n", h, p.client, p.window, p.outer, value(procGetDpiForWindow, uintptr(h)))
		done, next := p.step()
		if next == nil {
			return done, nil
		}
		return false, place(h, *next)
	}, nil)
	if err != nil {
		err = fmt.Errorf("%w; the client area is %v in a frame of %v, kago last asked for the frame %v", err, p.client, p.window, p.outer)
		return p.client, &driver.SizeError{Requested: [2]int{want.Dx(), want.Dy()}, Observed: [2]int{p.client.Dx(), p.client.Dy()}, Err: err}
	}
	return p.client, nil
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
		// The request landed, rounded through the window's own scale.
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

// slack is how far Windows can move an edge of the frame outer, computed
// for the client area want at the window's own DPI, when it applies the
// request to a window that is not DPI aware at scale: it converts the
// device pixels to the window's logical pixels and back, rounding both
// times, and stretches the frame, which the window's DPI of 96 drew
// thinner, by the scale. A window that keeps its own client size, as Tk
// does, then grows on one side by both borders' growth. At 100% the
// request lands as it is.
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
