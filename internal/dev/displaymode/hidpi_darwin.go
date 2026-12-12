//go:build darwin

package main

import (
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The displays of GitHub's macOS runners offer no HiDPI mode. A virtual
// display made with CGVirtualDisplay, a class of CoreGraphics without a
// public header, can have one: once the runner's display mirrors it and it
// takes the mode, the main display is the virtual one, with a backing scale
// of 2. A probe on macos-15 and macos-26 (2026-12-12) found that of the
// HiDPI modes only the first few changes take; later ones fail with 1001.
// The virtual display goes away with the process that made it.

// The run loop and the main queue serve the virtual display's callbacks on
// the main thread, which this lock keeps main on.
func init() { runtime.LockOSThread() }

// configureForSession keeps a display configuration until logout.
const configureForSession = 1

// millimetersPerPixel gives the virtual display the density of the probe's,
// 330 millimetres for 3840 pixels, about that of a Retina laptop.
const millimetersPerPixel = 330.0 / 3840

// cgSize is CGSize.
type cgSize struct {
	// W is the width.
	W float64
	// H is the height.
	H float64
}

var (
	cgConfigureDisplayMirrorOfDisplay func(config uintptr, display, primary uint32) int32
	cgDisplayCopyDisplayMode          func(display uint32) uintptr
	cgDisplayModeGetPixelWidth        func(mode uintptr) int
	cgDisplayModeGetPixelHeight       func(mode uintptr) int
	cgDisplayModeRelease              func(mode uintptr)
	cfRunLoopRunInMode                func(mode uintptr, seconds float64, returnAfterSource bool) int32
	cfRunLoopRun                      func()
	// defaultRunLoopMode is kCFRunLoopDefaultMode; duplicateModesKey is
	// kCGDisplayShowDuplicateLowResolutionModes, which lists the HiDPI modes.
	defaultRunLoopMode, duplicateModesKey uintptr
	// mainQueue is the main dispatch queue, &_dispatch_main_q.
	mainQueue uintptr
)

// runHiDPI makes the main display a HiDPI one of width by height points,
// prints its size and scale, and keeps it until the process ends.
func runHiDPI(width, height int) error {
	if err := bindHiDPI(); err != nil {
		return err
	}
	class := func(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
	if class("CGVirtualDisplay") == 0 {
		return fmt.Errorf("this macOS has no CGVirtualDisplay")
	}
	class("NSApplication").Send(objc.RegisterName("sharedApplication"))
	desc := class("CGVirtualDisplayDescriptor").Send(objc.RegisterName("new"))
	desc.Send(objc.RegisterName("setQueue:"), mainQueue)
	desc.Send(objc.RegisterName("setName:"), class("NSString").Send(objc.RegisterName("stringWithUTF8String:"), "kago"))
	// #nosec G115 -- The sizes are those of a display, far below 2^31.
	desc.Send(objc.RegisterName("setMaxPixelsWide:"), uint32(2*width))
	// #nosec G115 -- As above.
	desc.Send(objc.RegisterName("setMaxPixelsHigh:"), uint32(2*height))
	desc.Send(objc.RegisterName("setSizeInMillimeters:"), cgSize{W: float64(2*width) * millimetersPerPixel, H: float64(2*height) * millimetersPerPixel})
	desc.Send(objc.RegisterName("setProductID:"), uint32(0x1234))
	desc.Send(objc.RegisterName("setVendorID:"), uint32(0x3456))
	desc.Send(objc.RegisterName("setSerialNum:"), uint32(1))
	virtual := class("CGVirtualDisplay").Send(objc.RegisterName("alloc")).Send(objc.RegisterName("initWithDescriptor:"), desc)
	if virtual == 0 {
		return fmt.Errorf("making the virtual display failed")
	}
	id := objc.Send[uint32](virtual, objc.RegisterName("displayID"))
	settings := class("CGVirtualDisplaySettings").Send(objc.RegisterName("new"))
	settings.Send(objc.RegisterName("setHiDPI:"), uint32(1))
	// Given only the 2x mode, the display listed no HiDPI mode of it;
	// given the probe's four, 2, 5/3, 3/2 and 4/3 of the size, it did.
	modes := class("NSMutableArray").Send(objc.RegisterName("array"))
	for _, m := range [][2]int{{2, 1}, {5, 3}, {3, 2}, {4, 3}} {
		mode := class("CGVirtualDisplayMode").Send(objc.RegisterName("alloc")).Send(objc.RegisterName("initWithWidth:height:refreshRate:"), uint(width*m[0]/m[1]), uint(height*m[0]/m[1]), 60.0)
		modes.Send(objc.RegisterName("addObject:"), mode)
	}
	settings.Send(objc.RegisterName("setModes:"), modes)
	if !objc.Send[bool](virtual, objc.RegisterName("applySettings:"), settings) {
		return fmt.Errorf("the virtual display refused a %dx%d HiDPI mode", width, height)
	}
	var config uintptr
	if code := cgBeginDisplayConfiguration(&config); code != 0 {
		return fmt.Errorf("beginning the mirror configuration: error %d", code)
	}
	if code := cgConfigureDisplayMirrorOfDisplay(config, cgMainDisplayID(), id); code != 0 {
		return fmt.Errorf("mirroring the main display onto the virtual one: error %d", code)
	}
	if code := cgCompleteDisplayConfiguration(config, configureForSession); code != 0 {
		return fmt.Errorf("completing the mirror configuration: error %d", code)
	}
	options := class("NSDictionary").Send(objc.RegisterName("dictionaryWithObject:forKey:"),
		class("NSNumber").Send(objc.RegisterName("numberWithBool:"), true), objc.ID(duplicateModesKey))
	var hidpi uintptr
	for deadline := time.Now().Add(15 * time.Second); hidpi == 0 && time.Now().Before(deadline); {
		cfRunLoopRunInMode(defaultRunLoopMode, 0.5, false)
		hidpi = findMode(id, uintptr(options), width, height)
	}
	if hidpi == 0 {
		return fmt.Errorf("the virtual display %d (main %d) lists no %dx%d mode at 2 pixels a point; it lists %s", id, cgMainDisplayID(), width, height, listModes(id, uintptr(options)))
	}
	if code := cgBeginDisplayConfiguration(&config); code != 0 {
		return fmt.Errorf("beginning the mode configuration: error %d", code)
	}
	if code := cgConfigureDisplayWithDisplayMode(config, id, hidpi, 0); code != 0 {
		return fmt.Errorf("configuring the HiDPI mode: error %d", code)
	}
	if code := cgCompleteDisplayConfiguration(config, configureForSession); code != 0 {
		return fmt.Errorf("completing the mode configuration: error %d", code)
	}
	cfRunLoopRunInMode(defaultRunLoopMode, 1, false)
	if main := cgMainDisplayID(); main != id {
		return fmt.Errorf("the main display is %d, not the virtual display %d", main, id)
	}
	current := cgDisplayCopyDisplayMode(id)
	if current == 0 {
		return fmt.Errorf("the virtual display has no mode")
	}
	w, h, pw := cgDisplayModeGetWidth(current), cgDisplayModeGetHeight(current), cgDisplayModeGetPixelWidth(current)
	cgDisplayModeRelease(current)
	if w != width || h != height || pw != 2*width {
		return fmt.Errorf("the main display is %dx%d points, %d pixels wide, after the change", w, h, pw)
	}
	// os.Stdout is unbuffered: a reader sees the line before the wait.
	if _, err := fmt.Printf("%dx%d@200\n", width, height); err != nil {
		return err
	}
	// The display lasts as long as the process.
	cfRunLoopRun()
	return nil
}

// findMode returns the mode of display id that is width by height points
// at 2 pixels a point, or 0. options is the dictionary that lists such modes.
func findMode(id uint32, options uintptr, width, height int) uintptr {
	modes := cgDisplayCopyAllDisplayModes(id, options)
	if modes == 0 {
		return 0
	}
	// The mode outlives the list: the configuration retains it.
	for i := range cfArrayGetCount(modes) {
		m := cfArrayGetValueAtIndex(modes, i)
		if cgDisplayModeGetWidth(m) == width && cgDisplayModeGetHeight(m) == height && cgDisplayModeGetPixelWidth(m) == 2*width && cgDisplayModeGetPixelHeight(m) == 2*height {
			return m
		}
	}
	cfRelease(modes)
	return 0
}

// listModes describes the modes of display id, for an error.
func listModes(id uint32, options uintptr) string {
	modes := cgDisplayCopyAllDisplayModes(id, options)
	if modes == 0 {
		return "no modes"
	}
	defer cfRelease(modes)
	text := ""
	for i := range cfArrayGetCount(modes) {
		m := cfArrayGetValueAtIndex(modes, i)
		text += fmt.Sprintf(" %dx%d (%dx%d px)", cgDisplayModeGetWidth(m), cgDisplayModeGetHeight(m), cgDisplayModeGetPixelWidth(m), cgDisplayModeGetPixelHeight(m))
	}
	return text
}

// bindHiDPI binds what runHiDPI calls beyond bind's functions.
func bindHiDPI() (err error) {
	defer func() {
		// RegisterLibFunc panics on a missing symbol.
		if r := recover(); r != nil {
			err = fmt.Errorf("binding the HiDPI functions: %v", r)
		}
	}()
	open := func(path string) uintptr {
		h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		return h
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		return err
	}
	cf := open("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
	cg := open("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
	system := open("/usr/lib/libSystem.B.dylib")
	purego.RegisterLibFunc(&cgConfigureDisplayMirrorOfDisplay, cg, "CGConfigureDisplayMirrorOfDisplay")
	purego.RegisterLibFunc(&cgDisplayCopyDisplayMode, cg, "CGDisplayCopyDisplayMode")
	purego.RegisterLibFunc(&cgDisplayModeGetPixelWidth, cg, "CGDisplayModeGetPixelWidth")
	purego.RegisterLibFunc(&cgDisplayModeGetPixelHeight, cg, "CGDisplayModeGetPixelHeight")
	purego.RegisterLibFunc(&cgDisplayModeRelease, cg, "CGDisplayModeRelease")
	purego.RegisterLibFunc(&cfRunLoopRunInMode, cf, "CFRunLoopRunInMode")
	purego.RegisterLibFunc(&cfRunLoopRun, cf, "CFRunLoopRun")
	if defaultRunLoopMode, err = constant(cf, "kCFRunLoopDefaultMode"); err != nil {
		return err
	}
	if duplicateModesKey, err = constant(cg, "kCGDisplayShowDuplicateLowResolutionModes"); err != nil {
		return err
	}
	// dispatch_get_main_queue() is a macro for the address of this symbol.
	if mainQueue, err = purego.Dlsym(system, "_dispatch_main_q"); err != nil {
		return err
	}
	return nil
}

// constant returns the value of the global CFStringRef name in library.
func constant(library uintptr, name string) (uintptr, error) {
	address, err := purego.Dlsym(library, name)
	if err != nil {
		return 0, err
	}
	// #nosec G103 -- address is the symbol's variable, which holds a CFStringRef.
	return **(**uintptr)(unsafe.Pointer(&address)), nil
}
