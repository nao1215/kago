//go:build darwin

package main

import (
	"strings"
	"time"
)

// The macOS test client's windows besides the main one: the second window
// and a hidden main window, which keys open and the window shows before
// the key's handling ends.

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
func (a *cocoaApp) windowKey(e cocoaEvent) (bool, error) {
	if e.Win == "second" {
		switch {
		case e.Code == keyF10:
			a.hide()
		case e.Code == keyEscape:
			a.second = false
			a.change("close")
			if a.hidden {
				a.hidden = false
				a.change("show")
			}
		case strings.ContainsFunc(e.Chars, typed):
			a.secondColor = 0x2980b9
			path, err := a.secondFrame()
			if err != nil {
				return true, err
			}
			a.change("paint:" + path)
		}
		return true, nil
	}
	switch e.Code {
	case keyF6, keyF7:
		return true, a.openSecond()
	case keyF8:
		state := a.state
		time.AfterFunc(300*time.Millisecond, func() { a.changes <- state })
		a.hide()
		return true, nil
	case keyF12:
		if err := a.openSecond(); err != nil {
			return true, err
		}
		a.hide()
		return true, nil
	}
	return false, nil
}

// openSecond opens the green second window unless it is open.
func (a *cocoaApp) openSecond() error {
	if a.second {
		return nil
	}
	a.second, a.secondColor = true, 0x27ae60
	path, err := a.secondFrame()
	if err != nil {
		return err
	}
	a.change("second:" + path)
	return nil
}

// hide hides the main window.
func (a *cocoaApp) hide() {
	a.hidden = true
	a.change("hide")
}

// secondFrame paints the second window in its colour and returns the PNG.
func (a *cocoaApp) secondFrame() (string, error) {
	pixels := make([]byte, 160*120*4)
	paintDialog(pixels, 160, 120, 160*4, a.secondColor)
	return a.frame("second", pixels, 160, 120)
}

// change asks the window to make a change of its windows before the input
// in hand returns.
func (a *cocoaApp) change(op string) {
	a.reply = strings.TrimSpace(a.reply + " " + op)
}
