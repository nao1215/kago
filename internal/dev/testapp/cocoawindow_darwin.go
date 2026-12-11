//go:build darwin

package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ebitengine/purego/objc"
)

// The macOS test client's windows: the main window, its popup, the second
// window and a hidden main window, which keys open and the window server
// shows before the key's handling ends.

// Virtual key codes of the keys that change the windows.
const (
	keyEscape = 0x35
	keyF6     = 0x61
	keyF7     = 0x62
	keyF8     = 0x64
	keyF10    = 0x6D
	keyF12    = 0x6F
)

// windowKey handles a key that changes the windows, as the Win32 client
// does, and reports whether it did. F6 or F7 opens the second window, F8
// hides the main window for 300 ms, F12 opens the second window in place
// of the main one; to the second window, F10 hides the main window, Escape
// closes the second window and shows the main one again, and a character
// paints it blue.
func (a *cocoaApp) windowKey(e cocoaEvent) bool {
	if e.Win == "second" {
		switch {
		case e.Code == keyF10:
			a.hide()
		case e.Code == keyEscape:
			a.closeSecond()
			if a.hidden {
				a.hidden = false
				a.showMain()
			}
		case strings.ContainsFunc(e.Chars, typed):
			a.secondColor = 0x2980b9
			a.paintSecond()
			a.note("paint")
		}
		return true
	}
	switch e.Code {
	case keyF6, keyF7:
		a.openSecond()
	case keyF8:
		a.later(300*time.Millisecond, a.state)
		a.hide()
	case keyF12:
		a.openSecond()
		a.hide()
	default:
		return false
	}
	return true
}

// note records a window change the input in hand made and commits it to
// the window server now.
func (a *cocoaApp) note(change string) {
	a.reply = strings.TrimSpace(a.reply + " " + change)
	flush()
}

// newWindow returns a window with its client area at rect that stays
// alive when closed.
func newWindow(rect nsRect, style uint64) objc.ID {
	w := class("NSWindow").Send(sel("alloc")).Send(sel("initWithContentRect:styleMask:backing:defer:"), rect, style, uint64(backingBuffered), false)
	w.Send(sel("setReleasedWhenClosed:"), false)
	return w
}

// newView returns a test view of the size that shows its layer's contents
// from the top left.
func newView(width, height float64) objc.ID {
	v := class("KagoTestView").Send(sel("alloc")).Send(sel("initWithFrame:"), nsRect{Width: width, Height: height})
	v.Send(sel("setWantsLayer:"), true)
	// The value of kCAGravityTopLeft.
	v.Send(sel("layer")).Send(sel("setContentsGravity:"), nsString("topLeft"))
	return v
}

// openMain opens the main window with its client area at rect, the
// bottom-left corner in Cocoa's coordinates, and makes it key.
func (a *cocoaApp) openMain(rect nsRect) {
	a.mainWindow = newWindow(rect, a.style)
	a.mainWindow.Send(sel("setTitle:"), nsString("kago main"))
	a.view = newView(rect.Width, rect.Height)
	a.mainWindow.Send(sel("setContentView:"), a.view)
	a.mainWindow.Send(sel("setDelegate:"), a.controller)
	a.mainWindow.Send(sel("makeKeyAndOrderFront:"), objc.ID(0))
	a.mainWindow.Send(sel("makeFirstResponder:"), a.view)
}

// content returns the main window's client area in screen coordinates.
func (a *cocoaApp) content() nsRect {
	frame := objc.Send[nsRect](a.mainWindow, sel("frame"))
	return objc.Send[nsRect](a.mainWindow, sel("contentRectForFrameRect:"), frame)
}

// replaceMain closes the main window and opens a new one in its place,
// like an application whose splash window gives way to its main window.
func (a *cocoaApp) replaceMain() {
	old, rect := a.mainWindow, a.content()
	old.Send(sel("setDelegate:"), objc.ID(0))
	a.openMain(rect)
	old.Send(sel("close"))
	a.held = append(a.held, old)
	flush()
}

// togglePopup opens a green borderless 80x60 window over the client area
// at (80, 80), as the other clients open their popup, or closes it.
func (a *cocoaApp) togglePopup() error {
	if a.popup != 0 {
		a.mainWindow.Send(sel("removeChildWindow:"), a.popup)
		a.popup.Send(sel("orderOut:"), objc.ID(0))
		a.popup = 0
		a.note("popup")
		_, err := fmt.Fprintln(os.Stderr, "popup closed")
		return err
	}
	content := a.content()
	top := content.Y + content.Height
	a.popup = newWindow(nsRect{X: content.X + 80, Y: top - 80 - 60, Width: 80, Height: 60}, 0)
	a.popup.Send(sel("setHasShadow:"), false)
	green := class("NSColor").Send(sel("colorWithSRGBRed:green:blue:alpha:"), float64(0x27)/255, float64(0xae)/255, float64(0x60)/255, 1.0)
	a.popup.Send(sel("setBackgroundColor:"), green)
	// A child window stays above its parent and moves with it.
	a.mainWindow.Send(sel("addChildWindow:ordered:"), a.popup, windowAbove)
	a.popup.Send(sel("display"))
	a.note("popup")
	_, err := fmt.Fprintf(os.Stderr, "popup shown as window %d\n", objc.Send[int](a.popup, sel("windowNumber")))
	return err
}

// openSecond opens the green 160x120 second window, its client area 40
// points in from the main window's, and makes it key, unless it is open.
func (a *cocoaApp) openSecond() {
	if a.second {
		return
	}
	a.second, a.secondColor = true, 0x27ae60
	content := a.content()
	top := content.Y + content.Height
	a.secondWindow = newWindow(nsRect{X: content.X + 40, Y: top - 40 - 120, Width: 160, Height: 120}, styleTitled|styleClosable)
	a.secondWindow.Send(sel("setTitle:"), nsString("kago secondary"))
	a.secondView = newView(160, 120)
	a.secondWindow.Send(sel("setContentView:"), a.secondView)
	a.paintSecond()
	a.secondWindow.Send(sel("makeKeyAndOrderFront:"), objc.ID(0))
	a.secondWindow.Send(sel("makeFirstResponder:"), a.secondView)
	a.note("second")
}

// paintSecond paints the second window in its colour.
func (a *cocoaApp) paintSecond() {
	showImage(a.secondView, newImage(160, 120, func(pixels []byte, stride int) {
		paintDialog(pixels, 160, 120, stride, a.secondColor)
	}))
}

// closeSecond closes the second window.
func (a *cocoaApp) closeSecond() {
	a.second = false
	if a.secondWindow != 0 {
		a.secondWindow.Send(sel("orderOut:"), objc.ID(0))
		// KAGO_DIALOG_HIDE only orders it out, as a toolkit that keeps a
		// closed dialog for later, such as Swing, does.
		if os.Getenv("KAGO_DIALOG_HIDE") != "1" {
			a.secondWindow.Send(sel("close"))
		}
	}
	a.secondWindow, a.secondView = 0, 0
	a.note("close")
}

// hide hides the main window.
func (a *cocoaApp) hide() {
	a.hidden = true
	a.mainWindow.Send(sel("orderOut:"), objc.ID(0))
	a.note("hide")
}

// showMain shows the main window again and makes it key.
func (a *cocoaApp) showMain() {
	a.mainWindow.Send(sel("makeKeyAndOrderFront:"), objc.ID(0))
	a.note("show")
}
