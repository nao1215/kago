//go:build darwin

package macos

import (
	"errors"
	"fmt"
	"image"
	"math"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// Accessibility errors kago tells apart.
const (
	axSuccess = 0
	// axCannotComplete: the application did not answer in time, or exited.
	axCannotComplete = -25204
)

// AXValue types.
const (
	axValueCGPoint = 1
	axValueCGSize  = 2
	axValueCGRect  = 3
)

// errWindowGone reports a window the application no longer lists to the
// accessibility API, or a process that went away.
var errWindowGone = errors.New("the window is gone")

// axCopy returns the value of an attribute, which the caller releases, or
// 0 and the accessibility error.
func axCopy(element uintptr, attribute string) (uintptr, int32) {
	var value uintptr
	if code := axUIElementCopyAttributeValue(element, cfString(attribute), &value); code != axSuccess {
		return 0, code
	}
	return value, axSuccess
}

// axRect reads an AXValue holding a rectangle, a point or a size.
func axRect(value uintptr, kind uint32) (cgRect, bool) {
	var r cgRect
	var out unsafe.Pointer
	// #nosec G103 -- AXValueGetValue writes the CoreGraphics value of kind,
	// which the field it gets has the layout of.
	switch kind {
	case axValueCGRect:
		out = unsafe.Pointer(&r) // #nosec G103 -- see above.
	case axValueCGPoint:
		out = unsafe.Pointer(&r.Origin) // #nosec G103 -- see above.
	default:
		out = unsafe.Pointer(&r.Size) // #nosec G103 -- see above.
	}
	return r, value != 0 && axValueGetValue(value, kind, out)
}

// axFrame returns an element's frame in global points from the top left.
func axFrame(element uintptr) (cgRect, bool) {
	value, code := axCopy(element, "AXFrame")
	if code != axSuccess {
		return cgRect{}, false
	}
	defer cfRelease(value)
	return axRect(value, axValueCGRect)
}

// axWindowNumber returns the window server's number of an accessibility
// window element, and false on a system without _AXUIElementGetWindow.
func axWindowNumber(element uintptr) (uint32, bool) {
	if !haveAXUIElementGetWindow {
		return 0, false
	}
	var n uint32
	if axUIElementGetWindow(element, &n) != axSuccess {
		return 0, true
	}
	return n, true
}

// withWindow calls fn with the accessibility element of w, one of the
// application's windows or a sheet of one: by its window number, or by its
// frame where the system lacks numbers. It returns
// errWindowGone while the application does not list w, and errAppBusy while
// it is too busy to list its windows.
func withWindow(w appWindow, fn func(element uintptr) error) error {
	app := axUIElementCreateApplication(int32(w.pid)) // #nosec G115 -- process ids fit int32.
	defer cfRelease(app)
	list, code := axCopy(app, "AXWindows")
	if code == axCannotComplete {
		return fmt.Errorf("process %d did not list its windows to accessibility (error %d): %w", w.pid, code, errAppBusy)
	}
	if code != axSuccess {
		return fmt.Errorf("process %d lists no windows to accessibility (error %d): %w", w.pid, code, errWindowGone)
	}
	defer cfRelease(list)
	for i := range cfArrayGetCount(list) {
		if element := cfArrayGetValueAtIndex(list, i); isWindow(element, w) {
			return fn(element)
		}
	}
	// A sheet, such as the dialog Tk shows for a parent window, is a child
	// of its window, not one of AXWindows.
	for i := range cfArrayGetCount(list) {
		if found, err := withSheet(cfArrayGetValueAtIndex(list, i), w, fn); found {
			return err
		}
	}
	return fmt.Errorf("process %d does not list window %d to accessibility: %w", w.pid, w.id, errWindowGone)
}

// isWindow reports whether element is w: by its window number, or by its
// frame where the system lacks numbers.
func isWindow(element uintptr, w appWindow) bool {
	if n, ok := axWindowNumber(element); ok {
		return n == w.id
	}
	frame, ok := axFrame(element)
	return ok && rectangleOf(frame) == w.frame
}

// withSheet calls fn with the sheet of window that is w and reports whether
// it found one.
func withSheet(window uintptr, w appWindow, fn func(element uintptr) error) (bool, error) {
	children, code := axCopy(window, "AXChildren")
	if code != axSuccess {
		return false, nil
	}
	defer cfRelease(children)
	for i := range cfArrayGetCount(children) {
		child := cfArrayGetValueAtIndex(children, i)
		role, code := axCopy(child, "AXRole")
		if code != axSuccess {
			continue
		}
		sheet := goString(role) == "AXSheet"
		cfRelease(role)
		if sheet && isWindow(child, w) {
			return true, fn(child)
		}
	}
	return false, nil
}

// titleBar is the height of the standard title bar on this system, from
// NSWindow: 28 points on macOS 15, 32 on macOS 26.
var titleBar = sync.OnceValue(func() int {
	content := cgRect{Size: cgSize{W: 100, H: 100}}
	// Titled, closable, miniaturizable and resizable.
	frame := objc.Send[cgRect](objc.ID(objc.GetClass("NSWindow")), objc.RegisterName("frameRectForContentRect:styleMask:"), content, uint(1|2|4|8))
	return int(math.Round(frame.Size.H - content.Size.H))
})

// axInset returns how far the content of w starts below its frame: the
// standard title bar for a window that shows its title, none for a window
// that hides it and draws under a transparent title bar. found is false
// while the application does not list w to accessibility.
func axInset(w appWindow) (inset int, found bool) {
	err := withWindow(w, func(element uintptr) error {
		found = true
		if title, code := axCopy(element, "AXTitleUIElement"); code == axSuccess {
			cfRelease(title)
			inset = titleBar()
		}
		return nil
	})
	return inset, err == nil && found
}

// axRaise raises w among its application's windows and focuses it.
func axRaise(w appWindow) error {
	return withWindow(w, func(element uintptr) error {
		code := axUIElementPerformAction(element, cfString("AXRaise"))
		if code == axCannotComplete {
			return fmt.Errorf("raising window %d: accessibility error %d: %w", w.id, code, errAppBusy)
		}
		if code != axSuccess {
			return fmt.Errorf("raising window %d: accessibility error %d", w.id, code)
		}
		return nil
	})
}

// axPlace gives w the frame want, in global points from the top left. It
// sets only the position or the size that differs: a window that is not
// resizable refuses any size, also the one it has.
func axPlace(w appWindow, want image.Rectangle) error {
	to := cgRect{Origin: cgPoint{X: float64(want.Min.X), Y: float64(want.Min.Y)}, Size: cgSize{W: float64(want.Dx()), H: float64(want.Dy())}}
	return withWindow(w, func(element uintptr) error {
		moved, sized := int32(axSuccess), int32(axSuccess)
		if want.Min != w.frame.Min {
			at := axValueCreate(axValueCGPoint, unsafe.Pointer(&to.Origin)) // #nosec G103 -- AXValueCreate copies a CGPoint.
			defer cfRelease(at)
			moved = axUIElementSetAttributeValue(element, cfString("AXPosition"), at)
		}
		if want.Size() != w.frame.Size() {
			size := axValueCreate(axValueCGSize, unsafe.Pointer(&to.Size)) // #nosec G103 -- AXValueCreate copies a CGSize.
			defer cfRelease(size)
			sized = axUIElementSetAttributeValue(element, cfString("AXSize"), size)
		}
		if moved != axSuccess || sized != axSuccess {
			return &frameRefused{window: w.id, moved: moved, sized: sized}
		}
		return nil
	})
}

// frameRefused reports the accessibility errors of setting a window's
// position and size.
type frameRefused struct {
	window       uint32
	moved, sized int32
}

// Error names the window and the two accessibility errors.
func (e *frameRefused) Error() string {
	return fmt.Sprintf("window %d refused the frame: accessibility error %d for the position, %d for the size", e.window, e.moved, e.sized)
}

// Unwrap is errAppBusy when the application only could not answer yet, as
// one busy on its main thread does: every error is axCannotComplete, so
// asking again later can succeed.
func (e *frameRefused) Unwrap() error {
	if (e.moved == axSuccess || e.moved == axCannotComplete) && (e.sized == axSuccess || e.sized == axCannotComplete) {
		return errAppBusy
	}
	return nil
}

// errAppBusy reports an accessibility request the application did not
// answer within accessibilityTimeout: it is busy on its main thread.
var errAppBusy = errors.New("the application did not answer accessibility in time")

// axFocused returns the number and frame of the focused window of pid, ok
// false when it has none; the number is 0 on a system without numbers.
func axFocused(pid int) (window uint32, frame cgRect, ok bool) {
	app := axUIElementCreateApplication(int32(pid)) // #nosec G115 -- process ids fit int32.
	defer cfRelease(app)
	w, code := axCopy(app, "AXFocusedWindow")
	if code != axSuccess {
		return 0, cgRect{}, false
	}
	defer cfRelease(w)
	frame, ok = axFrame(w)
	window, _ = axWindowNumber(w)
	return window, frame, ok
}

// axFrontmost returns the process of the application that has the focus,
// 0 when none has.
func axFrontmost() int {
	system := axUIElementCreateSystemWide()
	defer cfRelease(system)
	app, code := axCopy(system, "AXFocusedApplication")
	if code != axSuccess {
		return 0
	}
	defer cfRelease(app)
	var pid int32
	if axUIElementGetPid(app, &pid) != axSuccess {
		return 0
	}
	return int(pid)
}

// axPing returns once the main thread of pid answered an accessibility
// request within timeout seconds, with the error code of the request.
func axPing(pid int, timeout float32) int32 {
	app := axUIElementCreateApplication(int32(pid)) // #nosec G115 -- process ids fit int32.
	defer cfRelease(app)
	axUIElementSetMessagingTimeout(app, timeout)
	role, code := axCopy(app, "AXRole")
	if code == axSuccess {
		cfRelease(role)
	}
	return code
}

// axPressClose presses the close button of every window of pid and returns
// how many it pressed. An application that exits as it closes the window
// cannot answer the press, which then reports that it could not complete:
// that press counts.
func axPressClose(pid int) int {
	app := axUIElementCreateApplication(int32(pid)) // #nosec G115 -- process ids fit int32.
	defer cfRelease(app)
	list, code := axCopy(app, "AXWindows")
	if code != axSuccess {
		return 0
	}
	defer cfRelease(list)
	pressed := 0
	for i := range cfArrayGetCount(list) {
		button, code := axCopy(cfArrayGetValueAtIndex(list, i), "AXCloseButton")
		if code != axSuccess {
			continue
		}
		if enabled, code := axCopy(button, "AXEnabled"); code == axSuccess {
			on := cfBooleanGetValue(enabled)
			cfRelease(enabled)
			if !on {
				cfRelease(button)
				continue
			}
		}
		if result := axUIElementPerformAction(button, cfString("AXPress")); result == axSuccess || result == axCannotComplete {
			pressed++
		}
		cfRelease(button)
	}
	return pressed
}

// rectangleOf rounds a CoreGraphics rectangle to whole points: a window
// can sit on half points, such as one NSWindow.center placed.
func rectangleOf(r cgRect) image.Rectangle {
	x, y := int(math.Round(r.Origin.X)), int(math.Round(r.Origin.Y))
	return image.Rect(x, y, x+int(math.Round(r.Size.W)), y+int(math.Round(r.Size.H)))
}
