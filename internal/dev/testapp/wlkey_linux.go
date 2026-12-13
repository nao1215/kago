//go:build linux

package main

import (
	"os"
	"time"
)

// Keysyms of the function keys the test client handles.
const (
	symF6     = 0xffc3
	symF7     = 0xffc4
	symF8     = 0xffc5
	symF9     = 0xffc6
	symF10    = 0xffc7
	symF11    = 0xffc8
	symF12    = 0xffc9
	symEscape = 0xff1b
)

// key handles a key press by keysym, with the meaning the X11 client gives
// the same key.
func (a *wlApp) key(sym uint32) error {
	received := time.Now()
	if r, ok := character(sym); ok {
		if err := a.receive(r); err != nil {
			return err
		}
	}
	if os.Getenv("KAGO_RECORD_ONLY") == "1" {
		// Only record the key, so any text can be typed.
		return nil
	}
	if a.helper {
		// The helper's dialog handles a key slowly, then turns blue.
		<-time.After(1200 * time.Millisecond)
		a.main.paint = a.paintSecondary(0x2980b9)
		return a.main.draw()
	}
	if handled, err := a.secondaryKey(sym); handled || err != nil {
		return err
	}
	if handled, err := a.windowKey(sym); handled || err != nil {
		return err
	}
	switch sym {
	case 'd', 'g':
		if sym == 'g' {
			a.markerAnimation = true
		}
		if err := timeline("input", received); err != nil {
			return err
		}
		if err := a.signal("busy"); err != nil {
			return err
		}
		time.AfterFunc(250*time.Millisecond, func() { a.changes <- 1 })
		return nil
	case 'a':
		a.animation = 12
		return a.signal("busy")
	case 'b':
		// Stay busy without reading events; input sent meanwhile is read late.
		<-time.After(1200 * time.Millisecond)
		return nil
	case 'y':
		<-time.After(1200 * time.Millisecond)
		a.state = 1
	case 'p':
		a.popup = !a.popup
	case 'q':
		os.Exit(0)
	case 'm':
		a.marker = !a.marker
	case 'r':
		a.state = 0
	case 't':
		return a.main.setTitle("kago retitled")
	case 'l':
		ballast := make([]byte, ballastSize)
		for i := 0; i < len(ballast); i += os.Getpagesize() {
			ballast[i] = 1
		}
		a.ballast = append(a.ballast, ballast)
		a.state = 1
	default:
		a.state = 1
	}
	if err := spin(os.Getenv("KAGO_BUSY_DRAW")); err != nil {
		return err
	}
	return a.main.draw()
}

// spin keeps the main loop on the CPU for the duration value names, if
// any, as a toolkit rendering with software GL does before its frame: the
// reader goroutine reads later input meanwhile.
func spin(value string) error {
	if value == "" {
		return nil
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		return err
	}
	for start := time.Now(); time.Since(start) < d; {
	}
	return nil
}

// windowKey handles the function keys that open, hide or resize windows
// and reports whether sym was one.
func (a *wlApp) windowKey(sym uint32) (bool, error) {
	switch sym {
	case symF8:
		a.hidden = true
		state := a.state
		time.AfterFunc(300*time.Millisecond, func() { a.changes <- state })
		return true, a.main.hide()
	case symF11:
		return true, a.startHelper()
	case symF12:
		// The second window replaces the main one, like a wizard's first page.
		if err := a.openSecondary(false); err != nil {
			return true, err
		}
		a.hidden = true
		return true, a.main.hide()
	case symF9:
		return true, a.main.resize(400, 300)
	case symF7:
		return true, a.openSecondary(false)
	case symF6:
		return true, a.openSecondary(true)
	}
	return false, nil
}

// receive appends r to the typed text and writes it to KAGO_TYPED.
func (a *wlApp) receive(r rune) error {
	a.text += string(r)
	return writeTyped(a.text)
}

// secondaryKey handles the keys that act on the second window and reports
// whether sym was one: F10 hides the main window while the second one is
// open, Escape closes the second window and shows a hidden main window, and
// any other key to the second window paints it blue.
func (a *wlApp) secondaryKey(sym uint32) (bool, error) {
	switch {
	case a.secondary == nil:
		return false, nil
	case sym == symF10:
		a.hidden = true
		return true, a.main.hide()
	case sym == symEscape:
		return true, a.closeSecondary()
	case a.keyFocus == a.secondary.surface:
		a.secondary.paint = a.paintSecondary(0x2980b9)
		return true, a.secondary.draw()
	}
	return false, nil
}
