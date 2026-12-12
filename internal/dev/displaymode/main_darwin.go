//go:build darwin

// Command displaymode sets the main display of a macOS CI runner to a mode
// of the width and height its arguments give, for good: a mode set only for
// the process reverts when it exits. It prints the size the display then
// has, and fails when the display has no such mode or does not take it.
//
// With -scale 200 it makes the main display a HiDPI (Retina) one of that
// size in points instead, which the runners' displays cannot be: see
// hidpi_darwin.go. That display lasts while the command runs, so the
// command stays after printing the size and the scale.
package main

import (
	"fmt"
	"os"
	"strconv"

	"github.com/ebitengine/purego"
)

// configurePermanently keeps a display configuration after the process.
const configurePermanently = 2

var (
	cfArrayGetCount                   func(array uintptr) int
	cfArrayGetValueAtIndex            func(array uintptr, index int) uintptr
	cfRelease                         func(ref uintptr)
	cgMainDisplayID                   func() uint32
	cgDisplayCopyAllDisplayModes      func(display uint32, options uintptr) uintptr
	cgDisplayModeGetWidth             func(mode uintptr) int
	cgDisplayModeGetHeight            func(mode uintptr) int
	cgBeginDisplayConfiguration       func(config *uintptr) int32
	cgConfigureDisplayWithDisplayMode func(config uintptr, display uint32, mode, options uintptr) int32
	cgCompleteDisplayConfiguration    func(config uintptr, option uint32) int32
	cgDisplayPixelsWide               func(display uint32) int
	cgDisplayPixelsHigh               func(display uint32) int
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		if _, werr := fmt.Fprintln(os.Stderr, "displaymode:", err); werr != nil {
			os.Exit(2) // stderr cannot carry the error; the distinct exit code does.
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	hidpi := len(args) == 4 && args[0] == "-scale" && args[1] == "200"
	if hidpi {
		args = args[2:]
	}
	if len(args) != 2 {
		return fmt.Errorf("usage: displaymode [-scale 200] WIDTH HEIGHT")
	}
	width, err := strconv.Atoi(args[0])
	if err != nil {
		return err
	}
	height, err := strconv.Atoi(args[1])
	if err != nil {
		return err
	}
	if err := bind(); err != nil {
		return err
	}
	if hidpi {
		return runHiDPI(width, height)
	}
	display := cgMainDisplayID()
	modes := cgDisplayCopyAllDisplayModes(display, 0)
	if modes == 0 {
		return fmt.Errorf("the main display lists no modes")
	}
	defer cfRelease(modes)
	var mode uintptr
	for i := range cfArrayGetCount(modes) {
		m := cfArrayGetValueAtIndex(modes, i)
		if cgDisplayModeGetWidth(m) == width && cgDisplayModeGetHeight(m) == height {
			mode = m
		}
	}
	if mode == 0 {
		return fmt.Errorf("the main display has no %dx%d mode", width, height)
	}
	var config uintptr
	if code := cgBeginDisplayConfiguration(&config); code != 0 {
		return fmt.Errorf("beginning the display configuration: error %d", code)
	}
	if code := cgConfigureDisplayWithDisplayMode(config, display, mode, 0); code != 0 {
		return fmt.Errorf("configuring the %dx%d mode: error %d", width, height, code)
	}
	if code := cgCompleteDisplayConfiguration(config, configurePermanently); code != 0 {
		return fmt.Errorf("completing the display configuration: error %d", code)
	}
	if w, h := cgDisplayPixelsWide(display), cgDisplayPixelsHigh(display); w != width || h != height {
		return fmt.Errorf("the display is %dx%d after the change", w, h)
	}
	_, err = fmt.Printf("%dx%d\n", width, height)
	return err
}

// bind binds the CoreFoundation and CoreGraphics functions.
func bind() (err error) {
	defer func() {
		// RegisterLibFunc panics on a missing symbol.
		if r := recover(); r != nil {
			err = fmt.Errorf("binding CoreGraphics: %v", r)
		}
	}()
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW)
	if err != nil {
		return err
	}
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW)
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&cfArrayGetCount, cf, "CFArrayGetCount")
	purego.RegisterLibFunc(&cfArrayGetValueAtIndex, cf, "CFArrayGetValueAtIndex")
	purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
	purego.RegisterLibFunc(&cgMainDisplayID, cg, "CGMainDisplayID")
	purego.RegisterLibFunc(&cgDisplayCopyAllDisplayModes, cg, "CGDisplayCopyAllDisplayModes")
	purego.RegisterLibFunc(&cgDisplayModeGetWidth, cg, "CGDisplayModeGetWidth")
	purego.RegisterLibFunc(&cgDisplayModeGetHeight, cg, "CGDisplayModeGetHeight")
	purego.RegisterLibFunc(&cgBeginDisplayConfiguration, cg, "CGBeginDisplayConfiguration")
	purego.RegisterLibFunc(&cgConfigureDisplayWithDisplayMode, cg, "CGConfigureDisplayWithDisplayMode")
	purego.RegisterLibFunc(&cgCompleteDisplayConfiguration, cg, "CGCompleteDisplayConfiguration")
	purego.RegisterLibFunc(&cgDisplayPixelsWide, cg, "CGDisplayPixelsWide")
	purego.RegisterLibFunc(&cgDisplayPixelsHigh, cg, "CGDisplayPixelsHigh")
	return nil
}
