package main

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

// key handles a key press and, with KAGO_TRACE_INPUTS=1, prints the state it left.
func (a *application) key(code xproto.Keycode, target xproto.Window) error {
	err := a.handleKey(code, target)
	if os.Getenv("KAGO_TRACE_INPUTS") == "1" {
		_, werr := fmt.Fprintf(os.Stdout, "keycode=%d state=%d marker=%t animation=%t\n", code, a.state, a.marker, a.markerAnimation)
		err = errors.Join(err, werr)
	}
	return err
}

func (a *application) handleKey(code xproto.Keycode, target xproto.Window) error {
	received := time.Now()
	mapping, err := xproto.GetKeyboardMapping(a.c, code, 1).Reply()
	if err != nil {
		return err
	}
	if len(mapping.Keysyms) == 0 {
		return nil
	}
	sym := mapping.Keysyms[0]
	if sym&0xff000000 == 0x01000000 {
		sym &= 0x00ffffff
	}
	if err := a.receive(rune(sym)); err != nil {
		return err
	}
	if handled, err := a.secondaryKey(sym, target); handled || err != nil {
		return err
	}
	switch mapping.Keysyms[0] {
	case 'd', 'g':
		if mapping.Keysyms[0] == 'g' {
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
	case 0xffc5:
		if err := xproto.UnmapWindowChecked(a.c, a.window).Check(); err != nil {
			return err
		}
		a.hidden = true
		state := a.state
		time.AfterFunc(300*time.Millisecond, func() { a.changes <- state })
		return nil
	case 0xffc8:
		return a.startHelper()
	case 0xffc9:
		// Open the second client in place of the main window, like a wizard
		// whose first page replaces it; Escape to it brings the main window back.
		if err := a.openSecondary(false); err != nil {
			return err
		}
		a.hidden = true
		return xproto.UnmapWindowChecked(a.c, a.window).Check()
	case 0xffc6:
		return xproto.ConfigureWindowChecked(a.c, a.window, xproto.ConfigWindowWidth|xproto.ConfigWindowHeight, []uint32{400, 300}).Check()
	case 0xffc4:
		return a.openSecondary(false)
	case 0xffc3:
		return a.openSecondary(true)
	case 'b':
		// Stay busy without reading events, like a toolkit loading a document
		// or compiling shaders; input sent meanwhile is read late.
		<-time.After(1200 * time.Millisecond)
		return nil
	case 'y':
		// Handle the key slowly, like a toolkit loading a module on first use.
		<-time.After(1200 * time.Millisecond)
		a.state = 1
	case 'p':
		return a.togglePopup()
	case 'q':
		// Exit mid-scenario, like a crash; the window vanishes without a replacement.
		os.Exit(0)
	case 'm':
		a.marker = !a.marker
	case 'r':
		a.state = 0
	default:
		a.state = 1
	}
	return a.draw()
}

// secondaryKey handles the keys that act on the second client and reports
// whether sym was one: F10 hides the main window while the second client is
// open, like a wizard that replaces it, Escape closes (or, with
// KAGO_DIALOG_HIDE, hides) the second client and
// maps a hidden main window again, and any other key to the second client
// paints it blue.
func (a *application) secondaryKey(sym xproto.Keysym, target xproto.Window) (bool, error) {
	switch {
	case a.secondary == 0:
		return false, nil
	case sym == 0xffc7:
		a.hidden = true
		return true, xproto.UnmapWindowChecked(a.c, a.window).Check()
	case sym == 0xff1b:
		// KAGO_DIALOG_HIDE unmaps the second client instead, as a toolkit
		// that keeps a closed dialog for later, such as Swing, does.
		var err error
		if os.Getenv("KAGO_DIALOG_HIDE") == "1" {
			err = xproto.UnmapWindowChecked(a.c, a.secondary).Check()
		} else {
			err = xproto.DestroyWindowChecked(a.c, a.secondary).Check()
		}
		a.secondary = 0
		if a.hidden {
			a.hidden = false
			err = errors.Join(err, xproto.MapWindowChecked(a.c, a.window).Check())
		}
		return true, err
	case target == a.secondary:
		if err := xproto.ChangeWindowAttributesChecked(a.c, target, xproto.CwBackPixel, []uint32{0x2980b9}).Check(); err != nil {
			return true, err
		}
		return true, xproto.ClearAreaChecked(a.c, true, target, 0, 0, 0, 0).Check()
	}
	return false, nil
}

// receive appends r to the typed text and, with KAGO_TYPED set, writes the text to that file.
func (a *application) receive(r rune) error {
	a.text += string(r)
	return writeTyped(a.text)
}

// writeTyped writes the text typed so far to the file KAGO_TYPED names, if any.
func writeTyped(text string) error {
	path := os.Getenv("KAGO_TYPED")
	if path == "" {
		return nil
	}
	// #nosec G703 -- KAGO_TYPED explicitly selects this test process's receipt file.
	return os.WriteFile(path, []byte(text), 0600)
}

// pointerEvent reports whether event is a button press, a release or a motion.
func pointerEvent(event xgb.Event) bool {
	switch event.(type) {
	case xproto.ButtonPressEvent, xproto.ButtonReleaseEvent, xproto.MotionNotifyEvent:
		return true
	}
	return false
}

// handleFrame dispatches the pointer events a framed client held since the
// last tick. A release after a motion of the same tick acts where the
// pointer was when the tick began, or where the button went down if it did
// in this tick: egui ignores the moves of the frame that ends a drag, so a
// drag whose press and release share a frame is a click.
func (a *application) handleFrame() error {
	held := a.held
	a.held = nil
	anchorX, anchorY := a.pointerX, a.pointerY
	moved := false
	for _, event := range held {
		switch e := event.(type) {
		case xproto.MotionNotifyEvent:
			moved = true
			a.pointerX, a.pointerY = e.EventX, e.EventY
		case xproto.ButtonPressEvent:
			anchorX, anchorY = e.EventX, e.EventY
			a.pointerX, a.pointerY = e.EventX, e.EventY
		case xproto.ButtonReleaseEvent:
			if moved {
				e.EventX, e.EventY = anchorX, anchorY
				event = e
			}
		}
		if err := a.dispatch(event); err != nil {
			return err
		}
	}
	return nil
}

// pointer handles a button press or release, the pointer entering the main
// window and a motion.
func (a *application) pointer(event xgb.Event) error {
	switch e := event.(type) {
	case xproto.ButtonPressEvent:
		if err := receipt("KAGO_EVENT_LOG", fmt.Sprintf("press@%d", e.Time)); err != nil {
			return err
		}
		if err := receipt("KAGO_POINTER_EVENTS", fmt.Sprintf("press %d %d", e.EventX, e.EventY)); err != nil {
			return err
		}
		a.pressed = e.Detail == 1
		switch e.Detail {
		case 1:
			a.state = 2
		case 3:
			a.state = 3
		case 4:
			a.state = 4
		case 5:
			a.state = 5
		}
		return a.draw()
	case xproto.ButtonReleaseEvent:
		if err := receipt("KAGO_POINTER_EVENTS", fmt.Sprintf("release %d %d", e.EventX, e.EventY)); err != nil {
			return err
		}
		a.pressed = false
	case xproto.EnterNotifyEvent:
		if e.Event == a.window {
			return receipt("KAGO_MOTION_LOG", fmt.Sprintf("enter %d %d", e.EventX, e.EventY))
		}
	case xproto.MotionNotifyEvent:
		if err := receipt("KAGO_MOTION_LOG", fmt.Sprintf("motion %d %d", e.EventX, e.EventY)); err != nil {
			return err
		}
		if a.pressed {
			a.state = 6
			return a.draw()
		}
	}
	return nil
}
