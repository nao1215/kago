//go:build darwin

package macos

import (
	"fmt"
	"math"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// The system frameworks the driver calls through purego, so kago needs no
// cgo: CoreFoundation for the values the others return, CoreGraphics for
// windows, images, events and displays, ApplicationServices for the
// accessibility API.
const (
	coreFoundationPath      = "/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation"
	coreGraphicsPath        = "/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics"
	applicationServicesPath = "/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices"
	appKitPath              = "/System/Library/Frameworks/AppKit.framework/AppKit"
)

// cgPoint is CoreGraphics' CGPoint, with CGFloat, 64 bits on every Mac
// kago runs on.
type cgPoint struct {
	// X is the horizontal position in points.
	X float64
	// Y is the vertical position in points, down from the top.
	Y float64
}

// cgSize is CoreGraphics' CGSize.
type cgSize struct {
	// W is the width in points.
	W float64
	// H is the height in points.
	H float64
}

// cgRect is CoreGraphics' CGRect.
type cgRect struct {
	// Origin is the top left corner.
	Origin cgPoint
	// Size is the width and height.
	Size cgSize
}

// CoreFoundation.
var (
	cfRelease                 func(ref uintptr)
	cfGetTypeID               func(ref uintptr) uintptr
	cfStringGetTypeID         func() uintptr
	cfStringCreateWithCString func(alloc uintptr, text string, encoding uint32) uintptr
	cfStringGetLength         func(text uintptr) int
	cfStringGetCString        func(text uintptr, buffer *byte, size int, encoding uint32) bool
	cfArrayGetCount           func(array uintptr) int
	cfArrayGetValueAtIndex    func(array uintptr, index int) uintptr
	cfDictionaryGetValue      func(dict, key uintptr) uintptr
	cfNumberGetValue          func(number uintptr, kind int, out unsafe.Pointer) bool
	cfBooleanGetValue         func(boolean uintptr) bool
	cfDataGetLength           func(data uintptr) int
	cfDataGetBytePtr          func(data uintptr) unsafe.Pointer
)

// CoreGraphics.
var (
	cgWindowListCopyWindowInfo         func(option, relativeTo uint32) uintptr
	cgWindowListCreateImage            func(bounds cgRect, option, window, imageOption uint32) uintptr
	cgImageGetWidth                    func(image uintptr) int
	cgImageGetHeight                   func(image uintptr) int
	cgImageGetBytesPerRow              func(image uintptr) int
	cgImageGetBitsPerPixel             func(image uintptr) int
	cgImageGetBitmapInfo               func(image uintptr) uint32
	cgImageGetDataProvider             func(image uintptr) uintptr
	cgDataProviderCopyData             func(provider uintptr) uintptr
	cgEventCreate                      func(source uintptr) uintptr
	cgEventGetLocation                 func(event uintptr) cgPoint
	cgEventCreateKeyboardEvent         func(source uintptr, key uint16, down bool) uintptr
	cgEventCreateMouseEvent            func(source uintptr, kind uint32, at cgPoint, button uint32) uintptr
	cgEventCreateScrollWheelEvent2     func(source uintptr, units, count uint32, wheel1, wheel2, wheel3 int32) uintptr
	cgEventKeyboardSetUnicodeString    func(event uintptr, length int, text *uint16)
	cgEventSetFlags                    func(event uintptr, flags uint64)
	cgEventSetIntegerValueField        func(event uintptr, field uint32, value int64)
	cgEventPost                        func(tap uint32, event uintptr)
	cgWarpMouseCursorPosition          func(at cgPoint) int32
	cgEventSourceCounterForEventType   func(state, kind uint32) uint32
	cgMainDisplayID                    func() uint32
	cgDisplayBounds                    func(display uint32) cgRect
	cgDisplayCopyDisplayMode           func(display uint32) uintptr
	cgDisplayModeGetWidth              func(mode uintptr) int
	cgDisplayModeGetPixelWidth         func(mode uintptr) int
	cgDisplayModeRelease               func(mode uintptr)
	cgPreflightScreenCaptureAccess     func() bool
	haveCGWindowListCreateImage        bool
	haveCGPreflightScreenCaptureAccess bool
)

// ApplicationServices: the accessibility API.
var (
	axUIElementCreateApplication   func(pid int32) uintptr
	axUIElementCreateSystemWide    func() uintptr
	axUIElementCopyAttributeValue  func(element, attribute uintptr, value *uintptr) int32
	axUIElementSetAttributeValue   func(element, attribute, value uintptr) int32
	axUIElementPerformAction       func(element, action uintptr) int32
	axUIElementSetMessagingTimeout func(element uintptr, seconds float32) int32
	axUIElementGetPid              func(element uintptr, pid *int32) int32
	axValueCreate                  func(kind uint32, value unsafe.Pointer) uintptr
	axValueGetValue                func(value uintptr, kind uint32, out unsafe.Pointer) bool
	axIsProcessTrusted             func() bool
	axUIElementGetWindow           func(element uintptr, window *uint32) int32
	haveAXUIElementGetWindow       bool
)

var (
	loadOnce sync.Once
	loadErr  error
)

// loadSystem binds the system functions once and reports a framework or
// function the system lacks. Optional functions, which only some macOS
// versions have, are left unbound with their have flag false.
func loadSystem() error {
	loadOnce.Do(func() { loadErr = bind() })
	return loadErr
}

func bind() (err error) {
	defer func() {
		// RegisterLibFunc panics on a missing symbol.
		if r := recover(); r != nil {
			err = fmt.Errorf("binding the macOS frameworks: %v", r)
		}
	}()
	open := func(path string) uintptr {
		handle, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		return handle
	}
	cf, cg, as := open(coreFoundationPath), open(coreGraphicsPath), open(applicationServicesPath)
	// AppKit registers NSWindow, whose class method gives the title bar height.
	open(appKitPath)
	for _, f := range []struct {
		fn     any
		handle uintptr
		name   string
	}{
		{&cfRelease, cf, "CFRelease"}, {&cfGetTypeID, cf, "CFGetTypeID"}, {&cfStringGetTypeID, cf, "CFStringGetTypeID"},
		{&cfStringCreateWithCString, cf, "CFStringCreateWithCString"}, {&cfStringGetLength, cf, "CFStringGetLength"},
		{&cfStringGetCString, cf, "CFStringGetCString"}, {&cfArrayGetCount, cf, "CFArrayGetCount"},
		{&cfArrayGetValueAtIndex, cf, "CFArrayGetValueAtIndex"}, {&cfDictionaryGetValue, cf, "CFDictionaryGetValue"},
		{&cfNumberGetValue, cf, "CFNumberGetValue"}, {&cfBooleanGetValue, cf, "CFBooleanGetValue"},
		{&cfDataGetLength, cf, "CFDataGetLength"}, {&cfDataGetBytePtr, cf, "CFDataGetBytePtr"},
		{&cgWindowListCopyWindowInfo, cg, "CGWindowListCopyWindowInfo"}, {&cgImageGetWidth, cg, "CGImageGetWidth"},
		{&cgImageGetHeight, cg, "CGImageGetHeight"}, {&cgImageGetBytesPerRow, cg, "CGImageGetBytesPerRow"},
		{&cgImageGetBitsPerPixel, cg, "CGImageGetBitsPerPixel"}, {&cgImageGetBitmapInfo, cg, "CGImageGetBitmapInfo"},
		{&cgImageGetDataProvider, cg, "CGImageGetDataProvider"}, {&cgDataProviderCopyData, cg, "CGDataProviderCopyData"},
		{&cgEventCreate, cg, "CGEventCreate"}, {&cgEventGetLocation, cg, "CGEventGetLocation"},
		{&cgEventCreateKeyboardEvent, cg, "CGEventCreateKeyboardEvent"}, {&cgEventCreateMouseEvent, cg, "CGEventCreateMouseEvent"},
		{&cgEventCreateScrollWheelEvent2, cg, "CGEventCreateScrollWheelEvent2"},
		{&cgEventKeyboardSetUnicodeString, cg, "CGEventKeyboardSetUnicodeString"}, {&cgEventSetFlags, cg, "CGEventSetFlags"},
		{&cgEventSetIntegerValueField, cg, "CGEventSetIntegerValueField"}, {&cgEventPost, cg, "CGEventPost"},
		{&cgWarpMouseCursorPosition, cg, "CGWarpMouseCursorPosition"},
		{&cgEventSourceCounterForEventType, cg, "CGEventSourceCounterForEventType"}, {&cgMainDisplayID, cg, "CGMainDisplayID"},
		{&cgDisplayBounds, cg, "CGDisplayBounds"}, {&cgDisplayCopyDisplayMode, cg, "CGDisplayCopyDisplayMode"},
		{&cgDisplayModeGetWidth, cg, "CGDisplayModeGetWidth"}, {&cgDisplayModeGetPixelWidth, cg, "CGDisplayModeGetPixelWidth"},
		{&cgDisplayModeRelease, cg, "CGDisplayModeRelease"},
		{&axUIElementCreateApplication, as, "AXUIElementCreateApplication"},
		{&axUIElementCreateSystemWide, as, "AXUIElementCreateSystemWide"},
		{&axUIElementCopyAttributeValue, as, "AXUIElementCopyAttributeValue"},
		{&axUIElementSetAttributeValue, as, "AXUIElementSetAttributeValue"},
		{&axUIElementPerformAction, as, "AXUIElementPerformAction"},
		{&axUIElementSetMessagingTimeout, as, "AXUIElementSetMessagingTimeout"},
		{&axUIElementGetPid, as, "AXUIElementGetPid"}, {&axValueCreate, as, "AXValueCreate"},
		{&axValueGetValue, as, "AXValueGetValue"}, {&axIsProcessTrusted, as, "AXIsProcessTrusted"},
	} {
		purego.RegisterLibFunc(f.fn, f.handle, f.name)
	}
	haveCGWindowListCreateImage = optional(&cgWindowListCreateImage, cg, "CGWindowListCreateImage")
	haveCGPreflightScreenCaptureAccess = optional(&cgPreflightScreenCaptureAccess, cg, "CGPreflightScreenCaptureAccess")
	// _AXUIElementGetWindow is not in the SDK headers; window managers such
	// as yabai have used it for years.
	haveAXUIElementGetWindow = optional(&axUIElementGetWindow, as, "_AXUIElementGetWindow")
	// Every accessibility request waits at most 2 seconds for the
	// application: a timeout set on the system-wide element is the default
	// of every element.
	axUIElementSetMessagingTimeout(axUIElementCreateSystemWide(), accessibilityTimeout)
	return nil
}

// accessibilityTimeout bounds one accessibility request, in seconds.
const accessibilityTimeout = 2

// optional binds name when the system has it and reports whether it does.
func optional(fn any, handle uintptr, name string) bool {
	if _, err := purego.Dlsym(handle, name); err != nil {
		return false
	}
	purego.RegisterLibFunc(fn, handle, name)
	return true
}

// cfStringEncodingUTF8 is kCFStringEncodingUTF8.
const cfStringEncodingUTF8 = 0x08000100

// cfStrings caches the CFStrings kago names keys and attributes with; they
// live as long as the process.
var cfStrings sync.Map

// cfString returns text as a CFString the caller does not release.
func cfString(text string) uintptr {
	if ref, ok := cfStrings.Load(text); ok {
		if s, ok := ref.(uintptr); ok {
			return s
		}
	}
	created := cfStringCreateWithCString(0, text, cfStringEncodingUTF8)
	if ref, loaded := cfStrings.LoadOrStore(text, created); loaded {
		cfRelease(created)
		if s, ok := ref.(uintptr); ok {
			return s
		}
	}
	return created
}

// goString returns the text of a CFString, or "" for anything else.
func goString(ref uintptr) string {
	if ref == 0 || cfGetTypeID(ref) != cfStringGetTypeID() {
		return ""
	}
	// UTF-8 takes at most 4 bytes for each UTF-16 unit, plus the terminator.
	buffer := make([]byte, 4*cfStringGetLength(ref)+1)
	if !cfStringGetCString(ref, &buffer[0], len(buffer), cfStringEncodingUTF8) {
		return ""
	}
	for i, b := range buffer {
		if b == 0 {
			return string(buffer[:i])
		}
	}
	return string(buffer)
}

// The CFNumber types kago reads.
const (
	cfNumberSInt64  = 4
	cfNumberFloat64 = 6
)

// cfInt returns a CFNumber as an integer, 0 for anything else.
func cfInt(ref uintptr) int64 {
	var v int64
	// #nosec G103 -- CFNumberGetValue writes one int64 to v.
	if ref == 0 || !cfNumberGetValue(ref, cfNumberSInt64, unsafe.Pointer(&v)) {
		return 0
	}
	return v
}

// cfFloat returns a CFNumber as a float, 0 for anything else.
func cfFloat(ref uintptr) float64 {
	var v float64
	// #nosec G103 -- CFNumberGetValue writes one float64 to v.
	if ref == 0 || !cfNumberGetValue(ref, cfNumberFloat64, unsafe.Pointer(&v)) {
		return 0
	}
	return v
}

// lookup returns the value of key in a CFDictionary, 0 when it has none.
func lookup(dict uintptr, key string) uintptr {
	return cfDictionaryGetValue(dict, cfString(key))
}

// cgRectNull is CGRectNull, which asks CGWindowListCreateImage for the
// window's own bounds.
var cgRectNull = cgRect{Origin: cgPoint{X: math.Inf(1), Y: math.Inf(1)}}
