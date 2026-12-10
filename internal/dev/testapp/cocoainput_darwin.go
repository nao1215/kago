//go:build darwin

package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/ebitengine/purego/objc"
)

// The macOS test client's input: the view's event methods turn an NSEvent
// into a cocoaEvent and handle it before they return.

// cocoaEvent is one input event a view received.
type cocoaEvent struct {
	// Kind is key, flags, press, release, motion or wheel.
	Kind string
	// Button is left, right or middle for pointer events.
	Button string
	// X is the horizontal position in view coordinates from the left.
	X int
	// Y is the vertical position in view coordinates from the top.
	Y int
	// Clicks is the event's click count.
	Clicks int
	// Mods names the held modifiers, "none" for none.
	Mods string
	// Time is the event's timestamp in milliseconds.
	Time int64
	// Delta is a wheel event's vertical delta.
	Delta float64
	// Down is whether a key event is a press.
	Down bool
	// Code is the virtual key code.
	Code int
	// Chars are the characters a key press typed.
	Chars string
	// Win names the window that received input: main or second.
	Win string
}

// pointer handles a button press, release or drag in view.
func (a *cocoaApp) pointer(view, e objc.ID, kind, button string) {
	x, y := location(view, e)
	timestamp := objc.Send[float64](e, sel("timestamp"))
	a.input(e, cocoaEvent{Kind: kind, Button: button, X: x, Y: y, Clicks: objc.Send[int](e, sel("clickCount")), Mods: mods(e), Time: int64(math.Round(timestamp * 1000))})
}

// wheel handles a scroll in view.
func (a *cocoaApp) wheel(view, e objc.ID) {
	x, y := location(view, e)
	a.input(e, cocoaEvent{Kind: "wheel", X: x, Y: y, Delta: objc.Send[float64](e, sel("deltaY")), Mods: mods(e)})
}

// keyEvent handles a key press or release.
func (a *cocoaApp) keyEvent(e objc.ID, down bool) {
	chars := ""
	if down {
		chars = goString(e.Send(sel("characters")))
	}
	a.input(e, cocoaEvent{Kind: "key", Down: down, Code: int(objc.Send[uint16](e, sel("keyCode"))), Chars: chars, Mods: mods(e)})
}

// flags handles a modifier key.
func (a *cocoaApp) flags(e objc.ID) {
	a.input(e, cocoaEvent{Kind: "flags", Code: int(objc.Send[uint16](e, sel("keyCode"))), Mods: mods(e)})
}

// input handles ev, which the NSEvent e carries, and commits the window
// changes its handling made before the event method returns.
func (a *cocoaApp) input(e objc.ID, ev cocoaEvent) {
	if a.err != nil {
		return
	}
	ev.Win = "main"
	if a.secondWindow != 0 && e.Send(sel("window")) == a.secondWindow {
		ev.Win = "second"
	}
	a.reply = ""
	a.fail(a.event(ev))
	flush()
}

// modifierCodes names the virtual keys of the modifiers in the log.
var modifierCodes = map[int]string{0x38: "shift", 0x3C: "shift", 0x3B: "ctrl", 0x3E: "ctrl", 0x3A: "alt", 0x3D: "alt", 0x37: "super", 0x36: "super"}

func (a *cocoaApp) event(e cocoaEvent) error {
	switch e.Kind {
	case "flags":
		name, ok := modifierCodes[e.Code]
		if !ok {
			return nil
		}
		verb := "released"
		if strings.Contains("+"+e.Mods+"+", "+"+name+"+") {
			verb = "pressed"
		}
		return receipt("KAGO_INPUT_LOG", fmt.Sprintf("key %#02x %s mods=%s", e.Code, verb, e.Mods))
	case "key":
		return a.key(e)
	case "press", "release":
		return a.button(e)
	case "motion":
		if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("motion %d %d", e.X, e.Y)); err != nil || !a.pressed {
			return err
		}
		a.state = 6
		a.draw()
	case "wheel":
		if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("wheel %g %d %d mods=%s", e.Delta, e.X, e.Y, e.Mods)); err != nil || e.Delta == 0 {
			return err
		}
		a.state = 5
		if e.Delta > 0 {
			a.state = 4
		}
		a.draw()
	}
	return nil
}

// key logs a key and handles the characters it typed as the other clients do.
func (a *cocoaApp) key(e cocoaEvent) error {
	verb := "released"
	if e.Down {
		verb = "pressed"
	}
	if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("key %#02x %s mods=%s", e.Code, verb, e.Mods)); err != nil || !e.Down {
		return err
	}
	if err := receipt("KAGO_EVENT_LOG", "key"); err != nil {
		return err
	}
	if a.windowKey(e) {
		return nil
	}
	for _, r := range e.Chars {
		if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("char %U mods=%s", r, e.Mods)); err != nil {
			return err
		}
		if !typed(r) {
			continue
		}
		a.text += string(r)
		if err := writeTyped(a.text); err != nil {
			return err
		}
		if os.Getenv("KAGO_RECORD_ONLY") == "1" {
			continue
		}
		err := a.command(r)
		if os.Getenv("KAGO_TRACE_INPUTS") == "1" {
			// Like the other clients, so the application log shows what was read.
			_, werr := fmt.Fprintf(os.Stdout, "char=%U state=%d marker=%t animation=%t reply=%q\n", r, a.state, a.marker, a.markerAnimation, a.reply)
			err = errors.Join(err, werr)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// typed reports whether r types text: control characters and the
// function keys' private-use characters type nothing.
func typed(r rune) bool {
	return r >= 0x20 && r != 0x7f && (r < 0xF700 || r > 0xF8FF)
}

// button logs a press or release; a left press paints state 2 and a right
// press state 3.
func (a *cocoaApp) button(e cocoaEvent) error {
	err := errors.Join(
		receipt("KAGO_INPUT_LOG", fmt.Sprintf("button %s %s %d %d mods=%s time=%d", e.Button, e.Kind, e.X, e.Y, e.Mods, e.Time)),
		receipt("KAGO_POINTER_EVENTS", fmt.Sprintf("%s %d %d", e.Kind, e.X, e.Y)),
	)
	if err != nil || e.Kind == "release" {
		a.pressed = false
		return err
	}
	if err := receipt("KAGO_EVENT_LOG", fmt.Sprintf("press@%d", e.Time)); err != nil {
		return err
	}
	if busy, err := time.ParseDuration(os.Getenv("KAGO_SLOW_PRESS")); err == nil {
		// KAGO_SLOW_PRESS keeps the main thread busy with the press, as an
		// application that starts work on it does (rosier begins a pan).
		<-time.After(busy)
	}
	switch e.Button {
	case "left":
		a.pressed = true
		a.state = 2
	case "right":
		a.state = 3
	default:
		return nil
	}
	a.draw()
	return nil
}

// command handles a character typed to the window with the meaning the X11
// client gives the key.
func (a *cocoaApp) command(r rune) error {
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
		// Stay busy without reading events; input sent meanwhile is read late.
		<-time.After(1200 * time.Millisecond)
		return nil
	case 'y':
		<-time.After(1200 * time.Millisecond)
		a.state = 1
	case 'q':
		os.Exit(0)
	case 'm':
		a.marker = !a.marker
	case 'r':
		a.state = 0
	case 't':
		a.mainWindow.Send(sel("setTitle:"), nsString("kago retitled"))
		return nil
	case 'p':
		return a.togglePopup()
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
	a.draw()
	return nil
}
