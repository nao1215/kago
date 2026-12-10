//go:build darwin

package main

import (
	"errors"
	"math"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The AppKit, Core Animation and Core Graphics calls of the macOS test
// client, made through the Objective-C runtime without cgo.

// Cocoa runs on the main thread: main runs runCocoa on the main goroutine,
// which this lock keeps on that thread.
func init() { runtime.LockOSThread() }

// nsRect is NSRect and CGRect: origin and size in points, origin bottom left.
type nsRect struct {
	// X is the origin's horizontal position.
	X float64
	// Y is the origin's vertical position.
	Y float64
	// Width is the horizontal size.
	Width float64
	// Height is the vertical size.
	Height float64
}

// nsPoint is NSPoint and CGPoint.
type nsPoint struct {
	// X is the horizontal position.
	X float64
	// Y is the vertical position.
	Y float64
}

// Window style masks and other AppKit constants.
const (
	styleTitled         = 1 << 0
	styleClosable       = 1 << 1
	styleMiniaturizable = 1 << 2
	styleResizable      = 1 << 3
	backingBuffered     = 2
	windowAbove         = 1
	activationRegular   = 0
	// eventApplicationDefined is NSEventTypeApplicationDefined.
	eventApplicationDefined = 15
	// bitmapBGRX is kCGImageAlphaNoneSkipFirst | kCGBitmapByteOrder32Little:
	// bytes of blue, green, red and an unused byte, as paintState writes.
	bitmapBGRX = 6 | 2<<12
)

// Core Graphics functions.
var (
	cgColorSpaceCreateWithName    func(name objc.ID) uintptr
	cgBitmapContextCreate         func(data unsafe.Pointer, width, height, bitsPerComponent, bytesPerRow, space uintptr, info uint32) uintptr
	cgBitmapContextGetData        func(context uintptr) unsafe.Pointer
	cgBitmapContextGetBytesPerRow func(context uintptr) uintptr
	cgBitmapContextCreateImage    func(context uintptr) uintptr
	cgContextRelease              func(context uintptr)
	cgImageRelease                func(image uintptr)
)

// selectors caches the selectors by name; only the main thread uses it.
var selectors = map[string]objc.SEL{}

// sel returns the selector of name.
func sel(name string) objc.SEL {
	s, ok := selectors[name]
	if !ok {
		s = objc.RegisterName(name)
		selectors[name] = s
	}
	return s
}

// class returns the class of name as a receiver.
func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

// loadFrameworks loads AppKit, Core Animation and Core Graphics and binds
// the Core Graphics functions.
func loadFrameworks() error {
	for _, framework := range []string{"AppKit", "QuartzCore"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+framework+".framework/"+framework, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return err
		}
	}
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&cgColorSpaceCreateWithName, cg, "CGColorSpaceCreateWithName")
	purego.RegisterLibFunc(&cgBitmapContextCreate, cg, "CGBitmapContextCreate")
	purego.RegisterLibFunc(&cgBitmapContextGetData, cg, "CGBitmapContextGetData")
	purego.RegisterLibFunc(&cgBitmapContextGetBytesPerRow, cg, "CGBitmapContextGetBytesPerRow")
	purego.RegisterLibFunc(&cgBitmapContextCreateImage, cg, "CGBitmapContextCreateImage")
	purego.RegisterLibFunc(&cgContextRelease, cg, "CGContextRelease")
	purego.RegisterLibFunc(&cgImageRelease, cg, "CGImageRelease")
	return nil
}

// nsString returns an autoreleased NSString of text.
func nsString(text string) objc.ID {
	return class("NSString").Send(sel("stringWithUTF8String:"), text)
}

// goString returns the text of an NSString, empty for nil.
func goString(s objc.ID) string {
	if s == 0 {
		return ""
	}
	return objc.Send[string](s, sel("UTF8String"))
}

// srgb is the colour space of the frames: the PNGs the client showed
// before carried no profile and were read as sRGB.
var srgb uintptr

// newImage returns a CGImage of width by height pixels that paint draws
// into rows of stride bytes, or 0 if Core Graphics cannot make one. The
// caller releases it.
func newImage(width, height int, paint func(pixels []byte, stride int)) uintptr {
	if srgb == 0 {
		// The name's value is its own spelling, as for every colour space name.
		srgb = cgColorSpaceCreateWithName(nsString("kCGColorSpaceSRGB"))
	}
	context := cgBitmapContextCreate(nil, uintptr(width), uintptr(height), 8, 0, srgb, bitmapBGRX)
	if context == 0 {
		return 0
	}
	defer cgContextRelease(context)
	stride := int(cgBitmapContextGetBytesPerRow(context))
	data := cgBitmapContextGetData(context)
	// #nosec G103 -- The context owns stride*height bytes at data until it is released.
	paint(unsafe.Slice((*byte)(data), stride*height), stride)
	return cgBitmapContextCreateImage(context)
}

// showImage makes image the contents of view's layer, drawn from the top
// left at one pixel a point, and releases it.
func showImage(view objc.ID, image uintptr) {
	if image == 0 {
		return
	}
	layer := view.Send(sel("layer"))
	layer.Send(sel("setContents:"), objc.ID(image))
	layer.Send(sel("setContentsScale:"), 1.0)
	cgImageRelease(image)
}

// flush commits the window and layer changes to the window server now,
// not at the end of the run loop pass.
func flush() { class("CATransaction").Send(sel("flush")) }

// registerClasses registers the view class that reports input to a and the
// controller class that reports close requests, resizes and state changes.
func registerClasses(a *cocoaApp) error {
	void := func(fn func(objc.ID)) func(objc.ID, objc.SEL, objc.ID) {
		return func(self objc.ID, _ objc.SEL, arg objc.ID) { fn(arg) }
	}
	yes := func(objc.ID, objc.SEL) bool { return true }
	yesFor := func(objc.ID, objc.SEL, objc.ID) bool { return true }
	pointer := func(kind, button string) func(objc.ID, objc.SEL, objc.ID) {
		return func(self objc.ID, _ objc.SEL, e objc.ID) { a.pointer(self, e, kind, button) }
	}
	_, viewErr := objc.RegisterClass("KagoTestView", objc.GetClass("NSView"), nil, nil, []objc.MethodDef{
		{Cmd: sel("acceptsFirstResponder"), Fn: yes},
		{Cmd: sel("acceptsFirstMouse:"), Fn: yesFor},
		{Cmd: sel("mouseDown:"), Fn: pointer("press", "left")},
		{Cmd: sel("mouseUp:"), Fn: pointer("release", "left")},
		{Cmd: sel("rightMouseDown:"), Fn: pointer("press", "right")},
		{Cmd: sel("rightMouseUp:"), Fn: pointer("release", "right")},
		{Cmd: sel("otherMouseDown:"), Fn: pointer("press", "middle")},
		{Cmd: sel("otherMouseUp:"), Fn: pointer("release", "middle")},
		{Cmd: sel("mouseDragged:"), Fn: pointer("motion", "left")},
		{Cmd: sel("scrollWheel:"), Fn: func(self objc.ID, _ objc.SEL, e objc.ID) { a.wheel(self, e) }},
		{Cmd: sel("keyDown:"), Fn: void(func(e objc.ID) { a.keyEvent(e, true) })},
		{Cmd: sel("keyUp:"), Fn: void(func(e objc.ID) { a.keyEvent(e, false) })},
		{Cmd: sel("flagsChanged:"), Fn: void(a.flags)},
	})
	_, controllerErr := objc.RegisterClass("KagoTestController", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		// The client decides whether to close: the window never closes itself.
		{Cmd: sel("windowShouldClose:"), Fn: func(objc.ID, objc.SEL, objc.ID) bool { a.fail(a.closeRequest()); return false }},
		{Cmd: sel("windowDidResize:"), Fn: void(func(objc.ID) { a.checkSize() })},
		{Cmd: sel("windowDidMove:"), Fn: void(func(objc.ID) { a.moved() })},
		{Cmd: sel("change:"), Fn: void(func(objc.ID) { a.drainChanges() })},
		{Cmd: sel("tick:"), Fn: void(func(objc.ID) { a.timerFired() })},
	})
	return errors.Join(viewErr, controllerErr)
}

// Modifier flags of NSEvent with their names in the log.
var modifierNames = [...]struct {
	bit  uint64
	name string
}{{1 << 17, "shift"}, {1 << 18, "ctrl"}, {1 << 19, "alt"}, {1 << 20, "super"}}

// mods names the modifiers held during e, "none" for none.
func mods(e objc.ID) string {
	flags := objc.Send[uint64](e, sel("modifierFlags"))
	names := ""
	for _, m := range modifierNames {
		if flags&m.bit != 0 {
			if names != "" {
				names += "+"
			}
			names += m.name
		}
	}
	if names == "" {
		return "none"
	}
	return names
}

// location returns where e happened in view's coordinates, origin top left.
func location(view, e objc.ID) (int, int) {
	p := objc.Send[nsPoint](e, sel("locationInWindow"))
	height := objc.Send[nsRect](view, sel("frame")).Height
	return int(math.Floor(p.X)), int(math.Floor(height - p.Y))
}
