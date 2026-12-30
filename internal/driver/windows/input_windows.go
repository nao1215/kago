//go:build windows

package windows

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	win "golang.org/x/sys/windows"

	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/gui"
)

// virtualKey is a key's virtual key code and whether Windows needs the
// extended flag to tell it from the numeric keypad key of the same code.
type virtualKey struct {
	code     uint16
	extended bool
}

// namedKeys maps the named keys of driver.NamedKeys that are not one
// character to virtual keys.
var namedKeys = map[string]virtualKey{
	"ctrl": {0x11, false}, "alt": {0x12, false}, "shift": {0x10, false}, "super": {0x5B, true},
	"enter": {0x0D, false}, "tab": {0x09, false}, "esc": {0x1B, false}, "space": {0x20, false}, "backspace": {0x08, false},
	"delete": {0x2E, true}, "insert": {0x2D, true}, "up": {0x26, true}, "down": {0x28, true}, "left": {0x25, true}, "right": {0x27, true},
	"home": {0x24, true}, "end": {0x23, true}, "pageup": {0x21, true}, "pagedown": {0x22, true},
	"f1": {0x70, false}, "f2": {0x71, false}, "f3": {0x72, false}, "f4": {0x73, false}, "f5": {0x74, false}, "f6": {0x75, false},
	"f7": {0x76, false}, "f8": {0x77, false}, "f9": {0x78, false}, "f10": {0x79, false}, "f11": {0x7A, false}, "f12": {0x7B, false},
}

// namedCharacters maps the named keys that stand for one character.
var namedCharacters = map[string]rune{
	"minus": '-', "hyphen": '-', "plus": '+', "comma": ',', "period": '.', "question": '?',
	"less": '<', "greater": '>', "bracketleft": '[', "bracketright": ']',
}

// Shift states VkKeyScanW reports in the high byte.
const (
	needsShift = 1
	needsCtrl  = 2
	needsAlt   = 4
)

// keyStroke is one key of a chord: a virtual key with the modifiers the
// keyboard layout needs for its character, or a character the layout has no
// key for, sent as a Unicode packet.
type keyStroke struct {
	key       virtualKey
	modifiers []virtualKey
	unicode   rune
}

// stroke resolves a key name of driver.ParseChord on the current keyboard layout.
func stroke(name string) (keyStroke, error) {
	if key, ok := namedKeys[name]; ok {
		return keyStroke{key: key}, nil
	}
	r, ok := namedCharacters[name]
	if !ok {
		if utf8.RuneCountInString(name) != 1 {
			return keyStroke{}, fmt.Errorf("unknown key %q", name)
		}
		r, _ = utf8.DecodeRuneInString(name)
	}
	if r > 0xFFFF {
		return keyStroke{unicode: r}, nil
	}
	// #nosec G115 -- r is a BMP character here.
	scan := value(procVkKeyScanW, uintptr(r))
	// The low word is -1 for a character the layout has no key for.
	if scan&0xffff == 0xffff {
		return keyStroke{unicode: r}, nil
	}
	k := keyStroke{key: virtualKey{code: uint16(scan & 0xff)}}
	for _, m := range []struct {
		bit uintptr
		key string
	}{{needsShift, "shift"}, {needsCtrl, "ctrl"}, {needsAlt, "alt"}} {
		if scan>>8&m.bit != 0 {
			k.modifiers = append(k.modifiers, namedKeys[m.key])
		}
	}
	return k, nil
}

// press and release are the events of a virtual key, with its scan code.
func press(k virtualKey) input   { return keyInputOf(k, 0) }
func release(k virtualKey) input { return keyInputOf(k, keyUp) }

func keyInputOf(k virtualKey, flags uint32) input {
	scan := value(procMapVirtualKeyW, uintptr(k.code), scanFromVirtual)
	if k.extended {
		flags |= keyExtended
	}
	// #nosec G115 -- Scan codes fit 16 bits.
	return keyEvent(k.code, uint16(scan), flags)
}

// unicodeEvents types r as Unicode packets, one per UTF-16 unit.
func unicodeEvents(r rune) []input {
	units := utf16.Encode([]rune{r})
	events := make([]input, 0, 2*len(units))
	for _, u := range units {
		events = append(events, keyEvent(0, u, keyUnicode))
	}
	for _, u := range units {
		events = append(events, keyEvent(0, u, keyUnicode|keyUp))
	}
	return events
}

// chordEvents presses the keys of a chord in order and releases them in
// reverse, adding the modifiers a key's character needs on the layout.
func chordEvents(text string) ([]input, error) {
	names, err := gui.ParseChord(text, runtime.GOOS)
	if err != nil {
		return nil, err
	}
	var down, up []input
	for _, name := range names {
		k, err := stroke(name)
		if err != nil {
			return nil, err
		}
		if k.unicode != 0 {
			down = append(down, unicodeEvents(k.unicode)...)
			continue
		}
		for _, m := range k.modifiers {
			down, up = append(down, press(m)), append([]input{release(m)}, up...)
		}
		down, up = append(down, press(k.key)), append([]input{release(k.key)}, up...)
	}
	return append(down, up...), nil
}

// typeEvents types text: line breaks and tabs as their keys, every other
// character as Unicode packets, so the keyboard layout does not matter.
func typeEvents(text string) []input {
	var events []input
	for _, r := range text {
		switch r {
		case '\n', '\r':
			events = append(events, press(namedKeys["enter"]), release(namedKeys["enter"]))
		case '\t':
			events = append(events, press(namedKeys["tab"]), release(namedKeys["tab"]))
		default:
			events = append(events, unicodeEvents(r)...)
		}
	}
	return events
}

// Input brings the addressed window to the foreground and sends one action
// as real input. Keys and buttons it pressed are released before it
// returns, also when it fails or human input stopped the session.
func (s *session) Input(ctx context.Context, in gui.Input) error {
	return s.bounded(ctx, func(ctx context.Context) (err error) {
		defer func() { err = errors.Join(err, s.input.do(ctx, s.input.releaseAll)) }()
		w, err := s.target(ctx)
		if err != nil {
			return err
		}
		if err := s.foreground(ctx, w.hwnd); err != nil {
			return err
		}
		// Attached before the input is sent, as sender.attach requires;
		// the fence after the input detaches.
		thread, err := win.GetWindowThreadProcessId(w.hwnd, nil)
		if err != nil {
			return err
		}
		if err := s.input.do(ctx, func() error { return s.input.attach(thread) }); err != nil {
			return err
		}
		var held []input
		for _, m := range in.Modifiers {
			k, ok := namedKeys[string(m)]
			if !ok {
				return fmt.Errorf("unknown modifier %q", m)
			}
			held = append(held, press(k))
		}
		if err := s.inject(ctx, held); err != nil {
			return err
		}
		switch in.Kind {
		case gui.Key:
			events, err := chordEvents(in.Text)
			if err != nil {
				return err
			}
			return s.inject(ctx, events)
		case gui.Type:
			return s.inject(ctx, typeEvents(in.Text))
		default:
			return s.pointer(ctx, w, in)
		}
	})
}

// inject sends events on the input thread, unless human input stopped the session.
func (s *session) inject(ctx context.Context, events []input) error {
	if err := s.monitor.interrupted(); err != nil {
		return err
	}
	return s.input.do(ctx, func() error { return s.input.send(events) })
}

// pointer moves to the first point in the client area of w and clicks,
// drags or scrolls there.
func (s *session) pointer(ctx context.Context, w appWindow, in gui.Input) error {
	p := in.Points
	if len(p) < 2 {
		return fmt.Errorf("pointer action needs coordinates")
	}
	if s.sel.selected != 0 && !s.scale.Point(image.Pt(p[0], p[1])).In(image.Rectangle{Max: w.client.Size()}) {
		return fmt.Errorf("pointer (%d, %d) is outside the selected window's client area of %dx%d device pixels at %d%% scale", p[0], p[1], w.client.Dx(), w.client.Dy(), s.scale)
	}
	at := func(x, y int) image.Point { return w.client.Min.Add(s.scale.Point(image.Pt(x, y))) }
	if err := s.moveTo(ctx, at(p[0], p[1])); err != nil {
		return err
	}
	switch in.Kind {
	case gui.Move:
		return nil
	case gui.Drag:
		if len(p) != 4 {
			return fmt.Errorf("drag needs four coordinates")
		}
		if err := s.inject(ctx, []input{button(mouseLeftDown, 0)}); err != nil {
			return err
		}
		s.pointerEvent(ctx, "drag press")
		release := func() error {
			err := s.inject(ctx, []input{button(mouseLeftUp, 0)})
			s.pointerEvent(ctx, "drag release")
			return err
		}
		for i, q := range kit.DragPath(p) {
			if err := s.moveTo(ctx, at(q.X, q.Y)); err != nil {
				return errors.Join(err, release())
			}
			s.pointerEvent(ctx, fmt.Sprintf("drag move %d", i+1))
		}
		// The press and the moves go through the attachment Input made,
		// with no fence between them. A fence detaches the input thread,
		// which changes the key state the application thread sees; with a
		// fence after each part, IDLE's drag on the Windows runner now and
		// then selected nothing, although the press, the moves and the
		// release reached it at the same points and times as in the drags
		// that selected (run 48662538558).
		//
		// The release waits until the application read the moves, so an
		// application that drags with OLE, as Qt does, is in DoDragDrop
		// before it: one that read the release before left the drag loop
		// waiting for more input, and Qt Designer dropped its widget only at
		// the next click. The drag rests releaseGap, detaches and fences
		// with a fresh attachment: a fence through the attachment made
		// before the drag stalled inside DoDragDrop, and a rest alone did
		// not let Qt Designer drop (run 48667158702).
		if err := kit.Pause(ctx, releaseGap); err != nil {
			return errors.Join(err, release())
		}
		err := s.input.do(ctx, s.input.detach)
		if err == nil {
			err = s.fence(ctx)
		}
		if err != nil {
			return errors.Join(err, release())
		}
		return release()
	case gui.Wheel:
		if len(p) != 3 {
			return fmt.Errorf("wheel needs three values")
		}
		return s.inject(ctx, wheelEvents(p[2]))
	case gui.Click:
		err := s.inject(ctx, clickEvents(in.Button, in.Count, tickCount()))
		s.pointerEvent(ctx, "click")
		return err
	default:
		return fmt.Errorf("unknown input %q", in.Kind)
	}
}

// button is a mouse button event stamped at time; 0 lets Windows stamp it.
func button(flags, time uint32) input {
	return input{kind: inputMouse, mouse: mouseInput{flags: flags, time: time}}
}

// clickGap is the time, in milliseconds, between the presses of a
// multi-click. The events go in one call with their times set, so the
// application sees the presses this far apart however busy kago or the
// system is, and well inside the double-click time (500 ms by default).
const clickGap = kit.ClickGap

// clickEvents presses and releases b count times, the last press at now
// and each earlier one clickGap before the next. A single click leaves the
// time to Windows.
func clickEvents(b gui.Button, count int, now uint32) []input {
	down := uint32(mouseLeftDown)
	switch b {
	case gui.Right:
		down = mouseRightDown
	case gui.Middle:
		down = mouseMiddleDown
	}
	count = max(count, 1)
	if count == 1 {
		now = 0
	}
	events := make([]input, 0, 2*count)
	for i := range count {
		// #nosec G115 -- count is one or two clicks.
		at := now - uint32(count-1-i)*clickGap
		events = append(events, button(down, at), button(down<<1, at))
	}
	return events
}

// wheelEvents scrolls notches: negative ones up, away from the user, as in
// the spec, which Windows reports as a positive delta.
func wheelEvents(notches int) []input {
	data := int32(wheelDelta)
	if notches > 0 {
		data = -data
	}
	events := make([]input, 0, max(notches, -notches))
	for range max(notches, -notches) {
		// #nosec G115 -- A negative delta travels as its two's complement.
		events = append(events, input{kind: inputMouse, mouse: mouseInput{flags: mouseWheel, data: uint32(data)}})
	}
	return events
}

// moveTo moves the pointer to the screen point and waits until Windows
// reports it there.
func (s *session) moveTo(ctx context.Context, to image.Point) error {
	x, y, width, height := metric(metricVirtualX), metric(metricVirtualY), metric(metricVirtualWidth), metric(metricVirtualHeight)
	if width < 2 || height < 2 {
		return fmt.Errorf("the virtual screen is %dx%d", width, height)
	}
	// Absolute coordinates span the virtual screen as 0 to 65535.
	normal := func(v, origin, size int) int32 {
		// #nosec G115 -- The result is within 0 to 65535 for points on the screen.
		return int32(((v-origin)*65535 + (size-1)/2) / (size - 1))
	}
	move := input{kind: inputMouse, mouse: mouseInput{dx: normal(to.X, x, width), dy: normal(to.Y, y, height), flags: mouseMove | mouseAbsolute | mouseVirtual}}
	if err := s.inject(ctx, []input{move}); err != nil {
		return err
	}
	var at point
	return poll(ctx, func() (bool, error) {
		if err := s.monitor.interrupted(); err != nil {
			return false, err
		}
		// #nosec G103 -- GetCursorPos writes the POINT it is given.
		if err := check(procGetCursorPos, uintptr(unsafe.Pointer(&at))); err != nil {
			return false, err
		}
		return int(at.x) == to.X && int(at.y) == to.Y, nil
	}, func(err error) error {
		return fmt.Errorf("pointer did not reach (%d, %d), remained at (%d, %d): %w", to.X, to.Y, at.x, at.y, err)
	})
}

// AwaitInputRead returns once the thread of the application's foreground
// window read the input sent before it, as fence describes, or at once when
// the foreground window is not the application's. A sent message such as
// WM_NULL would prove nothing: it is handled before queued input.
func (s *session) AwaitInputRead(ctx context.Context) error {
	return s.bounded(ctx, s.fence)
}

// sentinel is an unassigned virtual key: no keyboard layout gives it a
// character, so an application reads its key messages and types nothing.
var sentinel = virtualKey{code: 0xE8}

// fence returns once the thread of the foreground window read every input
// event sent before it. The input thread is attached to that thread, by
// Input before it sent the input or here, which makes the two share one key
// state; fence presses sentinel and waits until the
// shared state shows it down: the application thread updates that state
// when it takes the key message from its queue, after the messages queued
// before it and after handling them, as it handles one message at a time.
// It then releases sentinel the same way and detaches, once nothing kago
// sent is left to read. A foreground window that is not the application's
// returns at once, and so does an application that exited.
func (s *session) fence(ctx context.Context) error {
	foreground := win.GetForegroundWindow()
	if foreground == 0 {
		return nil
	}
	var pid uint32
	thread, err := win.GetWindowThreadProcessId(foreground, &pid)
	if err != nil {
		return fmt.Errorf("the foreground window %#x: %w", foreground, err)
	}
	ids, err := s.job.processes()
	if err != nil || !inJob(ids, pid) {
		return err
	}
	return s.input.do(ctx, func() (err error) {
		// A no-op after Input sent to this thread: attaching now would
		// reset the key state under the input left to read.
		if err := s.input.attach(thread); err != nil {
			return err
		}
		defer func() {
			// A thread that ended took its attachment with it, and
			// AttachThreadInput rejects the ended thread's id.
			if detached := s.input.detach(); s.app != nil && s.app.Running() {
				err = errors.Join(err, detached)
			}
		}()
		for _, down := range []bool{true, false} {
			event := press(sentinel)
			if !down {
				event = release(sentinel)
			}
			if err := s.input.send([]input{event}); err != nil {
				return err
			}
			err := poll(ctx, func() (bool, error) {
				// An application that exited reads nothing more; the
				// capture or window wait that follows reports the exit.
				if s.app != nil && !s.app.Running() {
					return true, nil
				}
				return value(procGetKeyState, uintptr(sentinel.code))&0x8000 != 0 == down, nil
			}, func(err error) error {
				return fmt.Errorf("the thread of window %#x did not read its input: %w", foreground, err)
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// virtualLeftButton is the virtual-key code of the left mouse button.
const virtualLeftButton = 0x01

// pointerEvent records, on the flight recording, where the pointer is and
// whether the left button is down: on the system (GetAsyncKeyState) and in
// the key state of the input thread, which while attached is the
// application thread's. The two can differ while the application has not
// read the input yet, or after an attachment changed; a drag that selects
// nothing in one application but not another needs both to tell why.
func (s *session) pointerEvent(ctx context.Context, part string) {
	var at point
	// #nosec G103 -- GetCursorPos writes the POINT it is given.
	cursor := check(procGetCursorPos, uintptr(unsafe.Pointer(&at))) == nil
	system := value(procGetAsyncKeyState, virtualLeftButton)&0x8000 != 0
	var thread bool
	var attached uint32
	if err := s.input.do(ctx, func() error {
		thread = value(procGetKeyState, virtualLeftButton)&0x8000 != 0
		attached = s.input.attached
		return nil
	}); err != nil {
		return
	}
	detail := map[string]any{"part": part, "button_down": system, "thread_button_down": thread, "attached_thread": attached}
	if cursor {
		detail["root"] = []int{int(at.x), int(at.y)}
	}
	s.Event("pointer", detail)
}

// releaseGap is how long a drag rests after its last move before it
// detaches and fences, so the application can take the moves with the
// attachment they were sent through.
const releaseGap = 50 * time.Millisecond
