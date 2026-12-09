//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"image"
	"slices"
	"unicode/utf8"

	"github.com/nao1215/kago/internal/driver"
)

// event is one Quartz event as the bridge posts it.
type event struct {
	// Kind is move, down, up, key or wheel.
	Kind string `json:"kind"`
	// X is the pointer's screen position of a pointer event.
	X int `json:"x,omitempty"`
	// Y is the pointer's screen position of a pointer event.
	Y int `json:"y,omitempty"`
	// Button names the button of a press, a release or a drag's move.
	Button string `json:"button,omitempty"`
	// Clicks is the click count a press or release carries.
	Clicks int `json:"clicks,omitempty"`
	// Code is the virtual key of a key event.
	Code uint16 `json:"code"`
	// Down tells a key press from a release.
	Down bool `json:"down,omitempty"`
	// Text is the text a key event types in place of its key's character.
	Text string `json:"text,omitempty"`
	// Lines is the signed line count of a wheel event, positive up.
	Lines int `json:"lines,omitempty"`
	// Flags are the modifier flags the event carries.
	Flags uint64 `json:"flags,omitempty"`
	// Pause is how long the bridge waits after the event, in milliseconds.
	Pause int `json:"pause,omitempty"`
}

// keyPress is a key a chord presses: a virtual key, the modifier flag it
// sets for a modifier, or the text it types for a character no key of the
// US layout types.
type keyPress struct {
	code uint16
	flag uint64
	text string
}

// presses resolves one key name of driver.ParseChord into the keys to
// press, the modifiers its character needs first.
func presses(name string) ([]keyPress, error) {
	if m, ok := modifierKeys[name]; ok {
		return []keyPress{{code: m.code, flag: m.flag}}, nil
	}
	if code, ok := namedKeys[name]; ok {
		return []keyPress{{code: code}}, nil
	}
	r, ok := namedCharacters[name]
	if !ok {
		if utf8.RuneCountInString(name) != 1 {
			return nil, fmt.Errorf("unknown key %q", name)
		}
		r, _ = utf8.DecodeRuneInString(name)
	}
	k, ok := usKeys[r]
	switch {
	case !ok:
		return []keyPress{{text: string(r)}}, nil
	case k.shift:
		return []keyPress{{code: modifierKeys["shift"].code, flag: flagShift}, {code: k.code}}, nil
	default:
		return []keyPress{{code: k.code}}, nil
	}
}

// chordEvents presses the keys of a chord in order and releases them in
// reverse. Each event carries the flags of the modifiers down at that
// moment: a modifier's own press sets its flag and its release clears it.
func chordEvents(text string) ([]event, error) {
	names, err := driver.ParseChord(text)
	if err != nil {
		return nil, err
	}
	var keys []keyPress
	for _, name := range names {
		k, err := presses(name)
		if err != nil {
			return nil, err
		}
		keys = append(keys, k...)
	}
	var flags uint64
	events := make([]event, 0, 2*len(keys))
	for _, k := range keys {
		flags |= k.flag
		events = append(events, event{Kind: "key", Code: k.code, Down: true, Text: k.text, Flags: flags})
	}
	for i := len(keys) - 1; i >= 0; i-- {
		flags &^= keys[i].flag
		events = append(events, event{Kind: "key", Code: keys[i].code, Text: keys[i].text, Flags: flags})
	}
	return events, nil
}

// typeEvents types text: line breaks and tabs as their keys, every other
// character as the text of a key event, so the keyboard layout does not
// matter.
func typeEvents(text string) []event {
	var events []event
	for _, r := range text {
		k := keyPress{text: string(r)}
		switch r {
		case '\n', '\r':
			k = keyPress{code: namedKeys["enter"]}
		case '\t':
			k = keyPress{code: namedKeys["tab"]}
		}
		events = append(events, event{Kind: "key", Code: k.code, Down: true, Text: k.text}, event{Kind: "key", Code: k.code, Text: k.text})
	}
	return events
}

// heldFlags returns the flags of the modifiers a pointer action holds.
func heldFlags(modifiers []driver.Modifier) (uint64, []uint16, error) {
	var flags uint64
	var codes []uint16
	for _, m := range modifiers {
		k, ok := modifierKeys[string(m)]
		if !ok {
			return 0, nil, fmt.Errorf("unknown modifier %q", m)
		}
		flags |= k.flag
		codes = append(codes, k.code)
	}
	return flags, codes, nil
}

// Input brings the addressed window to the front and sends one action as
// real input. Modifiers a pointer action holds are released before it
// returns, also when it fails.
func (s *session) Input(ctx context.Context, in driver.Input) error {
	return s.bounded(ctx, func(ctx context.Context) (err error) {
		w, err := s.target(ctx)
		if err != nil {
			return err
		}
		if err := s.foreground(ctx, w); err != nil {
			return err
		}
		switch in.Kind {
		case driver.Key:
			events, err := chordEvents(in.Text)
			if err != nil {
				return err
			}
			return s.post(ctx, events)
		case driver.Type:
			return s.post(ctx, typeEvents(in.Text))
		}
		flags, codes, err := heldFlags(in.Modifiers)
		if err != nil {
			return err
		}
		var held uint64
		for i, code := range codes {
			held |= modifierKeys[string(in.Modifiers[i])].flag
			if err := s.post(ctx, []event{{Kind: "key", Code: code, Down: true, Flags: held}}); err != nil {
				return err
			}
		}
		defer func() {
			for i := len(codes) - 1; i >= 0; i-- {
				held &^= modifierKeys[string(in.Modifiers[i])].flag
				err = errors.Join(err, s.post(context.WithoutCancel(ctx), []event{{Kind: "key", Code: codes[i], Flags: held}}))
			}
		}()
		return s.pointer(ctx, w, in, flags)
	})
}

// post sends events through the bridge.
func (s *session) post(ctx context.Context, events []event) error {
	return s.bridge.call(ctx, "post", map[string]any{"events": events}, nil)
}

// clickGap is the time, in milliseconds, between the presses of a
// multi-click: well inside the double-click interval (500 ms by default).
const clickGap = 30

// pointer moves to the first point in the client area of w and clicks,
// drags or scrolls there, every event carrying flags.
func (s *session) pointer(ctx context.Context, w appWindow, in driver.Input, flags uint64) error {
	p := in.Points
	if len(p) < 2 {
		return fmt.Errorf("pointer action needs coordinates")
	}
	if s.sel.selected != 0 && !image.Pt(p[0], p[1]).In(image.Rectangle{Max: w.client.Size()}) {
		return fmt.Errorf("pointer (%d, %d) is outside the selected window's client area %dx%d", p[0], p[1], w.client.Dx(), w.client.Dy())
	}
	at := func(x, y int) image.Point { return w.client.Min.Add(image.Pt(x, y)) }
	start := at(p[0], p[1])
	if err := s.moveTo(ctx, start, "", flags); err != nil {
		return err
	}
	switch in.Kind {
	case driver.Move:
		return nil
	case driver.Drag:
		if len(p) != 4 {
			return fmt.Errorf("drag needs four coordinates")
		}
		left := string(driver.Left)
		if err := s.post(ctx, []event{{Kind: "down", X: start.X, Y: start.Y, Button: left, Clicks: 1, Flags: flags}}); err != nil {
			return err
		}
		end := start
		for i := 1; i <= 5; i++ {
			end = at(p[0]+(p[2]-p[0])*i/5, p[1]+(p[3]-p[1])*i/5)
			if err := s.moveTo(ctx, end, left, flags); err != nil {
				return errors.Join(err, s.post(context.WithoutCancel(ctx), []event{{Kind: "up", X: end.X, Y: end.Y, Button: left, Clicks: 1, Flags: flags}}))
			}
		}
		return s.post(ctx, []event{{Kind: "up", X: end.X, Y: end.Y, Button: left, Clicks: 1, Flags: flags}})
	case driver.Wheel:
		if len(p) != 3 {
			return fmt.Errorf("wheel needs three values")
		}
		return s.scroll(ctx, wheelEvents(p[2], flags))
	case driver.Click:
		return s.post(ctx, clickEvents(start, in.Button, in.Count, flags))
	default:
		return fmt.Errorf("unknown input %q", in.Kind)
	}
}

// clickEvents presses and releases b count times at the point, each press
// numbered as the click count the application reads, clickGap apart.
func clickEvents(at image.Point, b driver.Button, count int, flags uint64) []event {
	if b == "" {
		b = driver.Left
	}
	count = max(count, 1)
	events := make([]event, 0, 2*count)
	for i := 1; i <= count; i++ {
		events = append(events,
			event{Kind: "down", X: at.X, Y: at.Y, Button: string(b), Clicks: i, Flags: flags},
			event{Kind: "up", X: at.X, Y: at.Y, Button: string(b), Clicks: i, Flags: flags})
		if i < count {
			events[len(events)-1].Pause = clickGap
		}
	}
	return events
}

// scroll posts wheel notches one at a time, each after the application read
// the one before. macOS joins scroll events an application has not read
// yet into one, and an application that counts events, such as one that
// zooms a step per event, would see fewer notches than the spec sent.
func (s *session) scroll(ctx context.Context, notches []event) error {
	for i, notch := range notches {
		if i > 0 {
			if err := s.fence(ctx); err != nil {
				return err
			}
		}
		if err := s.post(ctx, []event{notch}); err != nil {
			return err
		}
	}
	return nil
}

// wheelEvents scrolls notches, one line each: negative ones up, away from
// the user, as in the spec, which Quartz takes as a positive delta.
func wheelEvents(notches int, flags uint64) []event {
	line := -1
	if notches < 0 {
		line = 1
	}
	events := make([]event, 0, max(notches, -notches))
	for range max(notches, -notches) {
		events = append(events, event{Kind: "wheel", Lines: line, Flags: flags})
	}
	return events
}

// moveTo moves the pointer to the screen point, as a drag of button when it
// is set, and waits until the system reports it there.
func (s *session) moveTo(ctx context.Context, to image.Point, button string, flags uint64) error {
	if err := s.post(ctx, []event{{Kind: "move", X: to.X, Y: to.Y, Button: button, Flags: flags}}); err != nil {
		return err
	}
	var at point
	return poll(ctx, func() (bool, error) {
		if err := s.bridge.call(ctx, "cursor", nil, &at); err != nil {
			return false, err
		}
		return at.X == to.X && at.Y == to.Y, nil
	}, func(err error) error {
		return fmt.Errorf("pointer did not reach (%d, %d), remained at (%d, %d): %w", to.X, to.Y, at.X, at.Y, err)
	})
}

// pingTimeout bounds one accessibility request of the fence, in seconds;
// the fence repeats it until the operation timeout.
const pingTimeout = 1

// accessibility errors a busy application answers with.
const (
	axErrorCannotComplete = -25204
)

// AwaitInputRead returns once the frontmost application, when it is the
// application's, answered an accessibility request sent after the input.
// macOS serves the request on the application's main thread, so a thread
// still busy with earlier input answers it only once it is free again. At
// once when another application is in front.
func (s *session) AwaitInputRead(ctx context.Context) error {
	return s.bounded(ctx, s.fence)
}

// fence is AwaitInputRead within an operation.
func (s *session) fence(ctx context.Context) error {
	var front int
	if err := s.bridge.call(ctx, "frontmost", nil, &front); err != nil {
		return err
	}
	pids, err := s.processes()
	if err != nil {
		return err
	}
	if !slices.Contains(pids, front) {
		return nil
	}
	return poll(ctx, func() (bool, error) {
		var code int
		if err := s.bridge.call(ctx, "ping", map[string]any{"pid": front, "timeout": pingTimeout}, &code); err != nil {
			return false, err
		}
		switch code {
		case 0:
			return true, nil
		case axErrorCannotComplete:
			return false, nil
		default:
			// The application does not take accessibility requests,
			// such as one that is exiting: nothing to wait for.
			return true, nil
		}
	}, func(err error) error {
		return fmt.Errorf("process %d did not answer an accessibility request after the input: %w", front, err)
	})
}
