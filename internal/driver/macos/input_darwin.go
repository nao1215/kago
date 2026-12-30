//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/gui"
)

// event is one Quartz event post sends.
type event struct {
	// Kind is move, down, up, key or wheel.
	Kind string
	// X is the pointer's screen position of a pointer event.
	X int
	// Y is the pointer's screen position of a pointer event.
	Y int
	// Button names the button of a press, a release or a drag's move.
	Button string
	// Clicks is the click count a press or release carries.
	Clicks int
	// Code is the virtual key of a key event.
	Code uint16
	// Down tells a key press from a release.
	Down bool
	// Text is the text a key event types in place of its key's character.
	Text string
	// Lines is the signed line count of a wheel event, positive up.
	Lines int
	// Flags are the modifier flags the event carries.
	Flags uint64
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
	names, err := gui.ParseChord(text, runtime.GOOS)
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
		if name, ok := kit.TextKey(r); ok {
			k = keyPress{code: namedKeys[name]}
		}
		events = append(events, event{Kind: "key", Code: k.code, Down: true, Text: k.text}, event{Kind: "key", Code: k.code, Text: k.text})
	}
	return events
}

// heldFlags returns the flags of the modifiers a pointer action holds.
func heldFlags(modifiers []gui.Modifier) (uint64, []uint16, error) {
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
func (s *session) Input(ctx context.Context, in gui.Input) error {
	s.input.posted = time.Time{}
	return s.bounded(ctx, func(ctx context.Context) (err error) {
		w, err := s.target(ctx)
		if err != nil {
			return err
		}
		if err := s.foreground(ctx, w); err != nil {
			return err
		}
		if w.id == s.sel.subject {
			// The subject keeps its identity from now on, also off screen.
			s.sel.committed = true
		}
		// A recorded input's latency starts here. Listing the windows and
		// raising one above wait on the window server, which stalled them
		// for 300 ms on a runner; posting an event does not wait for it to
		// be handled.
		s.input.posted = time.Now()
		switch in.Kind {
		case gui.Key:
			events, err := chordEvents(in.Text)
			if err != nil {
				return err
			}
			return s.post(events)
		case gui.Type:
			return s.post(typeEvents(in.Text))
		}
		flags, codes, err := heldFlags(in.Modifiers)
		if err != nil {
			return err
		}
		var held uint64
		for i, code := range codes {
			held |= modifierKeys[string(in.Modifiers[i])].flag
			if err := s.post([]event{{Kind: "key", Code: code, Down: true, Flags: held}}); err != nil {
				return err
			}
		}
		defer func() {
			for i := len(codes) - 1; i >= 0; i-- {
				held &^= modifierKeys[string(in.Modifiers[i])].flag
				err = errors.Join(err, s.post([]event{{Kind: "key", Code: codes[i], Flags: held}}))
			}
		}()
		return s.pointer(ctx, w, in, flags)
	})
}

// Posted returns when the last Input had found and raised the window and
// began posting the action's events.
func (s *session) Posted() (time.Time, bool) {
	return s.input.posted, !s.input.posted.IsZero()
}

// Quartz event types and fields.
const (
	mouseMoved      = 5
	clickStateField = 1
	scrollByLine    = 1
)

// mouseTypes are the Quartz event types of each button's press, release
// and drag.
var mouseTypes = map[string]struct{ down, up, drag uint32 }{
	"left": {1, 2, 6}, "right": {3, 4, 7}, "middle": {25, 26, 27},
}

// buttonNumbers are the Quartz numbers of the buttons.
var buttonNumbers = map[string]uint32{"left": 0, "right": 1, "middle": 2}

// sessionTap is where kago posts its events: after the HID system, so the
// HID event counters count only what devices and people send, which is how
// the driver notices human input.
const sessionTap = 1

// post sends events in order: pointer moves, button presses and releases,
// keys and wheel notches. Every event carries the flags of the modifiers
// held, so the application reads them whatever the system's own state.
// Events posted after the HID system do not move the cursor, so a move
// warps it first.
func (s *session) post(events []event) error {
	for _, e := range events {
		created, err := quartzEvent(e)
		if err != nil {
			return err
		}
		cgEventSetFlags(created, e.Flags)
		cgEventPost(sessionTap, created)
		cfRelease(created)
	}
	return nil
}

// quartzEvent creates the Quartz event of e, which the caller releases.
func quartzEvent(e event) (uintptr, error) {
	at := cgPoint{X: float64(e.X), Y: float64(e.Y)}
	switch e.Kind {
	case "move":
		cgWarpMouseCursorPosition(at)
		kind := uint32(mouseMoved)
		if e.Button != "" {
			kind = mouseTypes[e.Button].drag
		}
		return cgEventCreateMouseEvent(0, kind, at, buttonNumbers[e.Button]), nil
	case "down", "up":
		types, ok := mouseTypes[e.Button]
		if !ok {
			return 0, fmt.Errorf("unknown button %q", e.Button)
		}
		kind := types.down
		if e.Kind == "up" {
			kind = types.up
		}
		created := cgEventCreateMouseEvent(0, kind, at, buttonNumbers[e.Button])
		cgEventSetIntegerValueField(created, clickStateField, int64(max(e.Clicks, 1)))
		return created, nil
	case "key":
		created := cgEventCreateKeyboardEvent(0, e.Code, e.Down)
		if e.Text != "" {
			// The text replaces the key's character whatever the keyboard layout.
			units := utf16.Encode([]rune(e.Text))
			cgEventKeyboardSetUnicodeString(created, len(units), &units[0])
		}
		return created, nil
	case "wheel":
		return cgEventCreateScrollWheelEvent2(0, scrollByLine, 1, int32(e.Lines), 0, 0), nil // #nosec G115 -- one notch.
	}
	return 0, fmt.Errorf("unknown event %q", e.Kind)
}

// pingTimeout bounds one accessibility request of the fence, in seconds;
// the fence repeats it until the operation timeout.
const pingTimeout = 1

// AwaitInputRead returns once the frontmost application, when it is the
// application's, answered two accessibility requests sent after the input,
// one after the other. macOS serves the requests on the application's main
// thread, so a thread still busy with earlier input answers only once it is
// free again. One answer is not enough: the run loop that delivers the
// request can be the one that queued the input, and AppKit reads its queue
// before it runs the loop again, so only the second answer comes after the
// input was read (one answer let macOS join two moves of a drag in 1 of 10
// runs). At once when another application is in front.
func (s *session) AwaitInputRead(ctx context.Context) error {
	return s.bounded(ctx, s.fence)
}

// fence is AwaitInputRead within an operation.
func (s *session) fence(ctx context.Context) error {
	front := axFrontmost()
	pids, err := s.processes()
	if err != nil {
		return err
	}
	if !slices.Contains(pids, front) {
		return nil
	}
	for range 2 {
		if err := ping(ctx, front); err != nil {
			return err
		}
	}
	return nil
}

// ping waits until process front answers one accessibility request.
func ping(ctx context.Context, front int) error {
	return poll(ctx, func() (bool, error) {
		switch axPing(front, pingTimeout) {
		case axSuccess:
			return true, nil
		case axCannotComplete:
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
