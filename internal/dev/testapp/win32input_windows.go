//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	win "golang.org/x/sys/windows"
)

// Virtual keys the client handles or reports.
const (
	vkShift   = 0x10
	vkControl = 0x11
	vkMenu    = 0x12
	vkEscape  = 0x1B
	vkLWin    = 0x5B
	vkRWin    = 0x5C
	vkF6      = 0x75
	vkF7      = 0x76
	vkF8      = 0x77
	vkF9      = 0x78
	vkF10     = 0x79
	vkF12     = 0x7B
)

// modifiers names the modifier keys held, read with GetKeyState as gpui
// reads them, or "none".
func modifiers() string {
	var held []string
	for _, m := range []struct {
		vk   uintptr
		name string
	}{{vkShift, "shift"}, {vkControl, "ctrl"}, {vkMenu, "alt"}, {vkLWin, "super"}, {vkRWin, "super"}} {
		// The high bit of the SHORT GetKeyState returns is set while the key is down.
		if w32(procGetKeyState, m.vk)&0x8000 != 0 && !strings.Contains(strings.Join(held, "+"), m.name) {
			held = append(held, m.name)
		}
	}
	if len(held) == 0 {
		return "none"
	}
	return strings.Join(held, "+")
}

// keyEvent logs a key press or release with the modifiers held and
// handles the function keys and Escape. A key the client does not know,
// such as an unassigned virtual key, changes nothing.
func (a *w32App) keyEvent(h win.HWND, vk uintptr, down bool) error {
	verb := "released"
	if down {
		verb = "pressed"
	}
	if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("key %#02x %s mods=%s", vk, verb, modifiers())); err != nil || !down {
		return err
	}
	if err := receipt("KAGO_EVENT_LOG", "key"); err != nil {
		return err
	}
	if a.secondary != 0 {
		switch vk {
		case vkF10:
			// The second window replaces the main one, like a wizard's page.
			return a.hide()
		case vkEscape:
			return a.closeSecondary()
		}
	}
	if h != a.main {
		return nil
	}
	switch vk {
	case vkF6:
		return a.openSecondary(true)
	case vkF7:
		return a.openSecondary(false)
	case vkF8:
		state := a.state
		a.later(300*time.Millisecond, state)
		return a.hide()
	case vkF9:
		frame := win.Rect{Right: 400, Bottom: 300}
		// #nosec G103 -- AdjustWindowRectEx updates the RECT it is given.
		w32(procAdjustWindowRectEx, uintptr(unsafe.Pointer(&frame)), styleOverlapped, 0, 0)
		// #nosec G115 -- Frame sizes are positive.
		w32(procSetWindowPos, uintptr(a.main), 0, 0, 0, uintptr(frame.Right-frame.Left), uintptr(frame.Bottom-frame.Top), positionNoZOrder|positionNoMove)
	case vkF12:
		if err := a.openSecondary(false); err != nil {
			return err
		}
		return a.hide()
	}
	return nil
}

// char handles a typed character. Surrogate pairs arrive as two messages.
func (a *w32App) char(h win.HWND, unit uint16) error {
	if utf16.IsSurrogate(rune(unit)) && a.surrogate == 0 {
		a.surrogate = unit
		return nil
	}
	r := rune(unit)
	if a.surrogate != 0 {
		r = utf16.DecodeRune(rune(a.surrogate), rune(unit))
		a.surrogate = 0
	}
	if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("char %U mods=%s", r, modifiers())); err != nil {
		return err
	}
	if r < 0x20 || r == 0x7f {
		return nil
	}
	a.text += string(r)
	if err := writeTyped(a.text); err != nil {
		return err
	}
	if os.Getenv("KAGO_RECORD_ONLY") == "1" {
		return nil
	}
	if h == a.secondary && a.secondary != 0 {
		a.secondaryColor = 0x2980b9
		redraw(a.secondary)
		return nil
	}
	if h != a.main {
		return nil
	}
	err := a.command(r)
	if os.Getenv("KAGO_TRACE_INPUTS") == "1" {
		_, werr := fmt.Fprintf(os.Stdout, "char=%U state=%d marker=%t animation=%t\n", r, a.state, a.marker, a.markerAnimation)
		err = errors.Join(err, werr)
	}
	return err
}

// command handles a character typed to the main window with the meaning
// the X11 client gives the key.
func (a *w32App) command(r rune) error {
	received := time.Now()
	switch r {
	case 'd', 'g':
		if r == 'g' {
			a.markerAnimation = true
		}
		if err := timeline("input", received); err != nil {
			return err
		}
		a.later(250*time.Millisecond, 1)
		return a.signal("busy")
	case 'a':
		a.animation = 12
		return a.signal("busy")
	case 'b':
		// Stay busy without reading messages; input sent meanwhile is read late.
		<-time.After(1200 * time.Millisecond)
		return nil
	case 'y':
		<-time.After(1200 * time.Millisecond)
		a.state = 1
	case 'p':
		return a.togglePopup()
	case 'q':
		os.Exit(0)
	case 'm':
		a.marker = !a.marker
	case 'r':
		a.state = 0
	case 't':
		title, err := win.UTF16PtrFromString("kago retitled")
		if err != nil {
			return err
		}
		// #nosec G103 -- SetWindowTextW reads the title.
		w32(procSetWindowTextW, uintptr(a.main), uintptr(unsafe.Pointer(title)))
		return nil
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
	redraw(a.main)
	return nil
}

// position decodes the client coordinates of a mouse message.
func position(lparam uintptr) (int, int) {
	// #nosec G115 -- Each word is a signed 16-bit coordinate.
	return int(int16(lparam & 0xffff)), int(int16(lparam >> 16 & 0xffff))
}

// button logs a button event with the modifiers held and the message time,
// and paints the state the X11 client paints for it.
func (a *w32App) button(h win.HWND, msg, lparam uintptr) error {
	x, y := position(lparam)
	name := map[uintptr]string{wmLButtonDown: "left", wmLButtonUp: "left", wmRButtonDown: "right", wmRButtonUp: "right", wmMButtonDown: "middle", wmMButtonUp: "middle"}[msg]
	down := msg == wmLButtonDown || msg == wmRButtonDown || msg == wmMButtonDown
	verb := "release"
	if down {
		verb = "press"
	}
	// #nosec G115 -- GetMessageTime returns the 32-bit millisecond clock.
	at := uint32(w32(procGetMessageTime))
	err := errors.Join(
		receipt("KAGO_INPUT_LOG", fmt.Sprintf("button %s %s %d %d mods=%s time=%d", name, verb, x, y, modifiers(), at)),
		receipt("KAGO_POINTER_EVENTS", fmt.Sprintf("%s %d %d", verb, x, y)),
	)
	if err != nil || !down {
		a.pressed = false
		return err
	}
	if err := receipt("KAGO_EVENT_LOG", fmt.Sprintf("press@%d", at)); err != nil {
		return err
	}
	if h != a.main {
		return nil
	}
	a.pressed = msg == wmLButtonDown
	switch msg {
	case wmLButtonDown:
		a.state = 2
	case wmRButtonDown:
		a.state = 3
	}
	redraw(a.main)
	return nil
}

// motion logs the pointer position and paints state 6 while the left
// button drags over the main window.
func (a *w32App) motion(h win.HWND, lparam uintptr) error {
	x, y := position(lparam)
	if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("motion %d %d", x, y)); err != nil {
		return err
	}
	if a.pressed && h == a.main && a.state != 6 {
		a.state = 6
		redraw(a.main)
	}
	return nil
}

// wheel logs a scroll; scrolling up paints state 4 and down state 5, as the
// X11 client does for buttons 4 and 5.
func (a *w32App) wheel(h win.HWND, wparam, lparam uintptr) error {
	// #nosec G115 -- The high word of wparam is the signed wheel delta.
	delta := int16(wparam >> 16 & 0xffff)
	x, y := position(lparam)
	// #nosec G115 -- The coordinates came from 16-bit words.
	at := winPoint{int32(x), int32(y)}
	// #nosec G103 -- ScreenToClient updates the POINT it is given.
	w32(procScreenToClient, uintptr(h), uintptr(unsafe.Pointer(&at)))
	if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("wheel %d %d %d mods=%s", delta, at.x, at.y, modifiers())); err != nil {
		return err
	}
	if h != a.main || delta == 0 {
		return nil
	}
	a.state = 5
	if delta > 0 {
		a.state = 4
	}
	redraw(a.main)
	return nil
}

// openSecondary opens the 160x120 second window over the main one, its
// client area 40 pixels in from the main window's; a dialog is owned by
// the main window.
func (a *w32App) openSecondary(dialog bool) error {
	if a.secondary != 0 {
		return nil
	}
	var owner win.HWND
	style := uintptr(styleOverlapped)
	if dialog {
		owner, style = a.main, styleDialog
	}
	at := a.clientOrigin()
	at.x, at.y = at.x+40, at.y+40
	a.secondaryColor = 0x27ae60
	var err error
	a.secondary, err = a.open("kago secondary", style, 0, owner, clientSize(160, 120), &at)
	return err
}

// closeSecondary destroys the second window and shows a hidden main window again.
func (a *w32App) closeSecondary() error {
	h := a.secondary
	a.secondary = 0
	// KAGO_DIALOG_HIDE hides the second window instead, as a toolkit that
	// keeps a closed dialog for later, such as Swing, does.
	if os.Getenv("KAGO_DIALOG_HIDE") == "1" {
		w32(procShowWindow, uintptr(h), showHide)
	} else {
		w32(procDestroyWindow, uintptr(h))
	}
	if a.hidden {
		a.hidden = false
		w32(procShowWindow, uintptr(a.main), showNormal)
	}
	return nil
}

// hide hides the main window.
func (a *w32App) hide() error {
	a.hidden = true
	w32(procShowWindow, uintptr(a.main), showHide)
	return nil
}

// togglePopup opens or closes an 80x60 green popup over the main window's
// client area at (80, 80). It is owned by the main window and never active,
// like a menu or a tooltip.
func (a *w32App) togglePopup() error {
	if a.popup != 0 {
		w32(procDestroyWindow, uintptr(a.popup))
		a.popup = 0
		return nil
	}
	at := a.clientOrigin()
	at.x, at.y = at.x+80, at.y+80
	var err error
	a.popup, err = a.open("kago popup", stylePopup, exNoActivate|exToolWindow, a.main, clientSize(80, 60), &at)
	return err
}
