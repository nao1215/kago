//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/nao1215/kago/internal/wlwire"
)

// Opcodes of wl_seat, wl_keyboard and wl_pointer.
const (
	seatGetPointer        = 0
	seatGetKeyboard       = 1
	seatEventCapabilities = 0
	seatPointer           = 1
	seatKeyboard          = 2

	keyboardEventKeymap    = 0
	keyboardEventEnter     = 1
	keyboardEventKey       = 3
	keyboardEventModifiers = 4

	pointerEventEnter        = 0
	pointerEventMotion       = 2
	pointerEventButton       = 3
	pointerEventAxis         = 4
	pointerEventFrame        = 5
	pointerEventAxisDiscrete = 8

	btnLeft   = 0x110
	btnRight  = 0x111
	btnMiddle = 0x112
	// pressed is the state of a pressed key or button.
	pressed = 1
)

// onSeat takes the keyboard and the pointer once the seat offers them.
func (a *wlApp) onSeat(msg wlwire.Message) error {
	if msg.Opcode != seatEventCapabilities {
		return nil
	}
	r := wlwire.Reader{B: msg.Body}
	caps := r.Uint()
	c := a.w.C
	if caps&seatKeyboard != 0 && a.keyboard == 0 {
		a.keyboard = c.NewID()
		a.w.Handle(a.keyboard, a.onKeyboard)
		if err := c.Send(a.seat, seatGetKeyboard, (&wlwire.Args{}).Uint(a.keyboard)); err != nil {
			return err
		}
	}
	if caps&seatPointer != 0 && a.pointer == 0 {
		a.pointer = c.NewID()
		a.w.Handle(a.pointer, a.onPointer)
		if err := c.Send(a.seat, seatGetPointer, (&wlwire.Args{}).Uint(a.pointer)); err != nil {
			return err
		}
	}
	return r.Err
}

func (a *wlApp) onKeyboard(msg wlwire.Message) error {
	r := wlwire.Reader{B: msg.Body}
	switch msg.Opcode {
	case keyboardEventKeymap:
		if r.Uint(); r.Err != nil {
			return r.Err
		}
		fd, err := a.w.C.TakeFD()
		if err != nil {
			return err
		}
		size := r.Uint()
		file := os.NewFile(uintptr(fd), "keymap")
		text := make([]byte, size)
		_, err = file.ReadAt(text, 0)
		if err = errors.Join(err, file.Close()); err != nil {
			return err
		}
		a.keys, err = parseKeymap(strings.TrimRight(string(text), "\x00"))
		if err != nil {
			return err
		}
		return receipt("KAGO_EVENT_LOG", "mapping")
	case keyboardEventEnter:
		r.Uint()
		a.keyFocus = r.Uint()
	case keyboardEventModifiers:
		r.Uint()
		a.modifiers = r.Uint()
		if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("modifiers %d", a.modifiers)); err != nil {
			return err
		}
	case keyboardEventKey:
		r.Uint()
		r.Uint()
		code, state := r.Uint(), r.Uint()
		if r.Err != nil {
			return r.Err
		}
		return a.keyEvent(code+8, state == pressed)
	}
	return r.Err
}

// keyEvent logs a key event by keysym and the modifiers held, and handles
// a press.
func (a *wlApp) keyEvent(code uint32, down bool) error {
	sym := a.keys.keysym(code, a.modifiers&1 != 0)
	state := "released"
	if down {
		state = "pressed"
	}
	if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("key %#x %s mods=%d", sym, state, a.modifiers)); err != nil {
		return err
	}
	if !down {
		return nil
	}
	if err := receipt("KAGO_EVENT_LOG", "key"); err != nil {
		return err
	}
	err := a.key(sym)
	if os.Getenv("KAGO_TRACE_INPUTS") == "1" {
		_, werr := fmt.Fprintf(os.Stdout, "keycode=%d state=%d marker=%t animation=%t\n", code, a.state, a.marker, a.markerAnimation)
		err = errors.Join(err, werr)
	}
	return err
}

func (a *wlApp) onPointer(msg wlwire.Message) error {
	r := wlwire.Reader{B: msg.Body}
	switch msg.Opcode {
	case pointerEventEnter:
		r.Uint()
		a.pointerFocus = r.Uint()
		a.px, a.py = r.Fixed(), r.Fixed()
	case pointerEventMotion:
		r.Uint()
		x, y := r.Fixed(), r.Fixed()
		if r.Err != nil {
			return r.Err
		}
		if a.batch == "frame" {
			a.held = append(a.held, heldPointer{motion: true, x: x, y: y})
			return nil
		}
		return a.motion(x, y)
	case pointerEventButton:
		r.Uint()
		at, button, state := r.Uint(), r.Uint(), r.Uint()
		if r.Err != nil {
			return r.Err
		}
		if a.batch != "" {
			a.held = append(a.held, heldPointer{at: at, button: button, down: state == pressed})
			return nil
		}
		return a.button(at, button, state == pressed)
	case pointerEventAxis:
		r.Uint()
		axis, value := r.Uint(), r.Fixed()
		if r.Err != nil {
			return r.Err
		}
		return a.axis(axis, value)
	case pointerEventAxisDiscrete:
		axis, steps := r.Uint(), r.Int()
		if r.Err != nil {
			return r.Err
		}
		a.scrolled = true
		return receipt("KAGO_INPUT_LOG", fmt.Sprintf("discrete %d %d", axis, steps))
	case pointerEventFrame:
		// A toolkit turns the scroll events of one frame into one scroll
		// event, as gpui does; the log marks where each ends.
		if !a.scrolled {
			return nil
		}
		a.scrolled = false
		return receipt("KAGO_INPUT_LOG", "frame")
	}
	return r.Err
}

// button logs a button event where the pointer is, with the modifiers the
// client saw, and paints the state the X11 client paints for it.
func (a *wlApp) button(at, button uint32, down bool) error {
	x, y := int(a.px), int(a.py)
	verb := "release"
	if down {
		verb = "press"
	}
	err := errors.Join(
		receipt("KAGO_INPUT_LOG", fmt.Sprintf("button %d %s %d %d mods=%d time=%d", button, verb, x, y, a.modifiers, at)),
		receipt("KAGO_POINTER_EVENTS", fmt.Sprintf("%s %d %d", verb, x, y)),
	)
	if err != nil || !down {
		a.pressed = false
		return err
	}
	if err := receipt("KAGO_EVENT_LOG", fmt.Sprintf("press@%d", at)); err != nil {
		return err
	}
	if a.pointerFocus != a.main.surface {
		return nil
	}
	a.pressed = button == btnLeft
	switch button {
	case btnLeft:
		a.state = 2
	case btnRight:
		a.state = 3
	}
	return a.main.draw()
}

// motion logs a pointer motion to x, y and paints the drag state while the
// left button is down over the main window.
func (a *wlApp) motion(x, y float64) error {
	a.px, a.py = x, y
	if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("motion %g %g", a.px, a.py)); err != nil {
		return err
	}
	if a.pressed && a.pointerFocus == a.main.surface {
		a.state = 6
		return a.main.draw()
	}
	return nil
}

// handleHeld handles the button events a "read" batch held, each at the
// pointer position after the read.
func (a *wlApp) handleHeld() error {
	held := a.held
	a.held = nil
	for _, b := range held {
		if err := a.button(b.at, b.button, b.down); err != nil {
			return err
		}
	}
	return nil
}

// handleFrame handles the pointer events a "frame" batch held since the
// last tick. A release after a motion of the same tick acts where the
// pointer was when the tick began, or where the button went down if it did
// in this tick.
func (a *wlApp) handleFrame() error {
	held := a.held
	a.held = nil
	anchorX, anchorY := a.px, a.py
	moved := false
	for _, e := range held {
		var err error
		switch {
		case e.motion:
			moved = true
			err = a.motion(e.x, e.y)
		case e.down:
			anchorX, anchorY = a.px, a.py
			err = a.button(e.at, e.button, true)
		case !moved:
			err = a.button(e.at, e.button, false)
		default:
			x, y := a.px, a.py
			a.px, a.py = anchorX, anchorY
			err = a.button(e.at, e.button, false)
			a.px, a.py = x, y
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// axis logs a scroll; on the vertical axis, scrolling up paints state 4
// and down state 5, as the X11 client does for buttons 4 and 5.
func (a *wlApp) axis(axis uint32, value float64) error {
	a.scrolled = true
	if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("axis %d %g mods=%d", axis, value, a.modifiers)); err != nil {
		return err
	}
	if axis != 0 || a.pointerFocus != a.main.surface || value == 0 {
		return nil
	}
	a.state = 5
	if value < 0 {
		a.state = 4
	}
	return a.main.draw()
}

// keymap holds the keysyms of each XKB keycode's first group, by shift
// level, from the keymap the compositor sends.
type keymap map[uint32][]uint32

var (
	keycodeLine = regexp.MustCompile(`<([^>]+)>\s*=\s*(\d+)\s*;`)
	aliasLine   = regexp.MustCompile(`alias\s+<([^>]+)>\s*=\s*<([^>]+)>\s*;`)
	keyBlock    = regexp.MustCompile(`(?s)\bkey\s+<([^>]+)>\s*\{(.*?)\}\s*;`)
)

// parseKeymap reads the keycodes and the first group's keysyms of an XKB
// text keymap.
func parseKeymap(text string) (keymap, error) {
	start := strings.Index(text, "xkb_symbols")
	if start < 0 {
		return nil, errors.New("the keymap has no xkb_symbols section")
	}
	codes := map[string]uint32{}
	for _, m := range keycodeLine.FindAllStringSubmatch(text[:start], -1) {
		n, err := strconv.ParseUint(m[2], 10, 32)
		if err == nil {
			codes[m[1]] = uint32(n)
		}
	}
	for _, m := range aliasLine.FindAllStringSubmatch(text[:start], -1) {
		if code, ok := codes[m[2]]; ok {
			codes[m[1]] = code
		}
	}
	keys := keymap{}
	for _, m := range keyBlock.FindAllStringSubmatch(text[start:], -1) {
		code, ok := codes[m[1]]
		if !ok {
			continue
		}
		body := m[2]
		if i := strings.Index(body, "symbols["); i >= 0 {
			body = body[i+len("symbols["):]
			body = body[strings.Index(body, "]")+1:]
		}
		open, end := strings.Index(body, "["), strings.Index(body, "]")
		if open < 0 || end < open {
			continue
		}
		var syms []uint32
		for _, name := range strings.Split(body[open+1:end], ",") {
			syms = append(syms, keysymOf(strings.TrimSpace(name)))
		}
		keys[code] = syms
	}
	if len(keys) == 0 {
		return nil, errors.New("the keymap binds no key")
	}
	return keys, nil
}

// keysym is the keysym of code at the shift level, 0 without one.
func (k keymap) keysym(code uint32, shift bool) uint32 {
	syms := k[code]
	switch {
	case len(syms) == 0:
		return 0
	case shift && len(syms) > 1:
		return syms[1]
	}
	return syms[0]
}

// namedKeysyms are the keysyms the test client handles that a keymap can
// write by name, other than characters and function keys.
var namedKeysyms = map[string]uint32{
	"Escape": 0xff1b, "Return": 0xff0d, "Tab": 0xff09, "BackSpace": 0xff08,
	"space": ' ', "exclam": '!', "quotedbl": '"', "numbersign": '#', "dollar": '$', "percent": '%', "ampersand": '&', "apostrophe": '\'',
	"parenleft": '(', "parenright": ')', "asterisk": '*', "plus": '+', "comma": ',', "minus": '-', "period": '.', "slash": '/',
	"colon": ':', "semicolon": ';', "less": '<', "equal": '=', "greater": '>', "question": '?', "at": '@', "bracketleft": '[',
	"backslash": '\\', "bracketright": ']', "asciicircum": '^', "underscore": '_', "grave": '`', "braceleft": '{', "bar": '|',
	"braceright": '}', "asciitilde": '~',
}

// keysymOf reads one keysym of a keymap, written as a number, a single
// character, U and a hex code point, a function key or a name of
// namedKeysyms; any other name reads as 0.
func keysymOf(name string) uint32 {
	if n, err := strconv.ParseUint(name, 0, 32); err == nil && strings.HasPrefix(name, "0x") {
		return uint32(n)
	}
	if runes := []rune(name); len(runes) == 1 {
		return unicodeKeysym(runes[0])
	}
	if hex, ok := strings.CutPrefix(name, "U"); ok && len(hex) >= 4 {
		if n, err := strconv.ParseUint(hex, 16, 21); err == nil {
			// #nosec G115 -- ParseUint bounds n to 21 bits, every code point.
			return unicodeKeysym(rune(n))
		}
	}
	if n, ok := strings.CutPrefix(name, "F"); ok {
		if f, err := strconv.Atoi(n); err == nil && f >= 1 && f <= 35 {
			// #nosec G115 -- f is between 1 and 35.
			return 0xffbe + uint32(f-1)
		}
	}
	return namedKeysyms[name]
}

// unicodeKeysym is r's keysym: its code point up to Latin-1, the Unicode
// keysym range above.
func unicodeKeysym(r rune) uint32 {
	// #nosec G115 -- A rune of a code point is not negative.
	if r < 0x100 {
		return uint32(r)
	}
	return 0x01000000 | uint32(r)
}

// character is the character a keysym types: printable Latin-1 or a
// Unicode keysym.
func character(sym uint32) (rune, bool) {
	switch {
	case sym&0xff000000 == 0x01000000:
		return rune(sym & 0xffffff), true
	case sym >= 0x20 && sym <= 0x7e, sym >= 0xa0 && sym <= 0xff:
		return rune(sym), true
	}
	return 0, false
}
