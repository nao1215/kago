// Package gui holds the vocabulary the spec and every driver share: the
// display systems, the size limits of a client, the input operations with
// their keys, buttons and modifiers, and the window an input is aimed at.
package gui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxSide is the largest width or height of a client area, in logical
	// pixels, and of a captured or approved frame, in device pixels.
	MaxSide = 8192
	// MaxPixels bounds the area of the same client areas and frames.
	MaxPixels = 32_000_000
)

// CheckSize accepts dimensions in 1..MaxSide whose area is at most MaxPixels.
func CheckSize(width, height int) error {
	if width < 1 || height < 1 || width > MaxSide || height > MaxSide || int64(width)*int64(height) > MaxPixels {
		return fmt.Errorf("dimensions must be in 1..%d and at most %d pixels, got %dx%d", MaxSide, MaxPixels, width, height)
	}
	return nil
}

// SizeError reports a client that did not take the requested size. The engine
// turns it into the user-facing diagnostic.
type SizeError struct {
	// Requested is the size the driver asked for.
	Requested [2]int
	// Observed is the client size when the driver gave up.
	Observed [2]int
	// Minimum is the smallest size the client accepts, when Hint names where it came from.
	Minimum [2]int
	// Hint names the client property that published Minimum; empty when the client published none.
	Hint string
	// Err is why the driver stopped waiting, such as its operation deadline.
	Err error
}

// Error states the requested, observed and minimum sizes.
func (e *SizeError) Error() string {
	if e.Hint != "" {
		return fmt.Sprintf("requested %dx%d, observed client %dx%d; %s minimum %dx%d", e.Requested[0], e.Requested[1], e.Observed[0], e.Observed[1], e.Hint, e.Minimum[0], e.Minimum[1])
	}
	return fmt.Sprintf("window size did not settle: got %dx%d, want %dx%d: %v", e.Observed[0], e.Observed[1], e.Requested[0], e.Requested[1], e.Err)
}

// Unwrap returns why waiting stopped.
func (e *SizeError) Unwrap() error { return e.Err }

// Fits returns the smallest size covering the request and the published minimum,
// or the observed size when the client published no minimum.
func (e *SizeError) Fits() [2]int {
	other := e.Observed
	if e.Hint != "" {
		other = e.Minimum
	}
	return [2]int{max(e.Requested[0], other[0]), max(e.Requested[1], other[1])}
}

// Modifier names a key held throughout a pointer action.
type Modifier string

// Modifier keys; each is also a named key of a chord.
const (
	// Ctrl is the control key.
	Ctrl Modifier = "ctrl"
	// Alt is the alt key.
	Alt Modifier = "alt"
	// Shift is the shift key.
	Shift Modifier = "shift"
	// Super is the super (logo) key.
	Super Modifier = "super"
	// CmdOrCtrl is Command on macOS and Control on Linux and Windows.
	CmdOrCtrl Modifier = "cmdorctrl"
)

// Modifiers lists the accepted modifier names.
var Modifiers = []Modifier{Ctrl, Alt, Shift, Super, CmdOrCtrl}

// Resolve returns the physical modifier for the given Go operating system.
func (m Modifier) Resolve(goos string) Modifier {
	if m != CmdOrCtrl {
		return m
	}
	if goos == "darwin" {
		return Super
	}
	return Ctrl
}

// NamedKeys lists the named keys drivers accept after chord resolution.
var NamedKeys = append([]string{string(Ctrl), string(Alt), string(Shift), string(Super)},
	"enter", "tab", "esc", "space", "backspace", "delete", "insert",
	"up", "down", "left", "right", "home", "end", "pageup", "pagedown",
	"f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9", "f10", "f11", "f12",
	"minus", "hyphen", "plus", "comma", "period", "question", "less", "greater", "bracketleft", "bracketright",
)

// chordAliases expands atago's single-name chords.
var chordAliases = map[string][]string{"backtab": {"shift", "tab"}}

// ParseChord splits a key value into the keys pressed in order and released
// in reverse. Keys join with '-' as in atago's send key: ctrl-a, ctrl-shift-n,
// shift-tab. A lone "-" is the minus key; inside a chord write minus or hyphen.
// Each key is a named key or one character, and cmdorctrl becomes the
// modifier it means on goos, a Go operating system name.
func ParseChord(text, goos string) ([]string, error) {
	if text == "-" {
		return []string{"minus"}, nil
	}
	if keys, ok := chordAliases[strings.ToLower(text)]; ok {
		return append([]string(nil), keys...), nil
	}
	parts := strings.Split(text, "-")
	for i, part := range parts {
		mod := Modifier(strings.ToLower(part))
		switch {
		case part == "":
			return nil, fmt.Errorf("key %q has an empty key; join keys with '-' as in ctrl-a, and write minus for the - key", text)
		case utf8.RuneCountInString(part) == 1:
		case slices.Contains(Modifiers, mod):
			key := string(mod.Resolve(goos))
			if slices.Contains(parts[:i], key) {
				return nil, fmt.Errorf("key %q has duplicate modifier %q", text, key)
			}
			parts[i] = key
		case namedKey(part):
			parts[i] = strings.ToLower(part)
		case strings.Contains(part, "+"):
			return nil, fmt.Errorf("key %q joins keys with '+'; join them with '-' as atago does, e.g. ctrl-a", text)
		default:
			return nil, fmt.Errorf("key %q has unknown key %q. Use a single character or one of %s, %s", text, part, strings.Join(NamedKeys, ", "), CmdOrCtrl)
		}
	}
	return parts, nil
}

func namedKey(name string) bool {
	for _, key := range NamedKeys {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}

// InputKind names one input operation.
type InputKind string

// Input operations the engine sends.
const (
	// Key sends a key chord.
	Key InputKind = "key"
	// Type types literal text.
	Type InputKind = "type"
	// Click presses and releases a pointer button at a point.
	Click InputKind = "click"
	// Move moves the pointer to a point.
	Move InputKind = "move"
	// Drag holds the primary button from one point to another.
	Drag InputKind = "drag"
	// Wheel scrolls signed notches at a point.
	Wheel InputKind = "wheel"
)

// Pointer reports whether the operation carries client coordinates.
func (k InputKind) Pointer() bool { return k != "" && k != Key && k != Type }

// Button names a pointer button for clicks.
type Button string

// Pointer buttons a click can press; empty means Left.
const (
	// Left is the primary button.
	Left Button = "left"
	// Right is the secondary button.
	Right Button = "right"
	// Middle is the middle button.
	Middle Button = "middle"
)

// Buttons lists the accepted button names.
var Buttons = []Button{Left, Right, Middle}

// Window selects the client a step addresses.
type Window string

// Window selections; empty means Subject.
const (
	// Subject is the scenario's pinned application client.
	Subject Window = "subject"
	// Active is the active application client other than the subject.
	Active Window = "active"
)

// SelectsActive reports whether w selects the active window instead of the
// subject, which "" and subject select. Any other selection is an error.
func (w Window) SelectsActive() (bool, error) {
	switch w {
	case "", Subject:
		return false, nil
	case Active:
		return true, nil
	}
	return false, fmt.Errorf("unknown window selection %q", w)
}

// Windows lists the accepted window selections.
var Windows = []Window{Subject, Active}

// Display names the display a run drives, the key a spec's vars give a
// value for.
type Display string

// The displays of the drivers.
const (
	// DisplayX11 is X11 applications on the Linux driver.
	DisplayX11 Display = "x11"
	// DisplayWayland is native Wayland clients on the Linux Wayland driver.
	DisplayWayland Display = "wayland"
	// DisplayWindows is the interactive desktop of the Windows driver.
	DisplayWindows Display = "windows"
	// DisplayMacOS is the desktop of the macOS driver.
	DisplayMacOS Display = "macos"
)

// Displays lists every display, in the order messages name them.
var Displays = []Display{DisplayX11, DisplayWayland, DisplayWindows, DisplayMacOS}

// Input describes an action in logical client coordinates.
type Input struct {
	// Button selects the pointer button for clicks.
	Button Button
	// Count selects one or two clicks; zero defaults to one.
	Count int
	// Kind names the input operation.
	Kind InputKind
	// Text holds a key chord or literal text.
	Text string
	// Points holds coordinates and wheel counts.
	Points []int
	// Modifiers holds keys pressed throughout a pointer action.
	Modifiers []Modifier
}

// PointerPoints returns the values of a pointer action: an x and a y
// first, then the end of a drag or the notches of a wheel. A drag needs four
// values and a wheel three; the error names what is missing.
func (in Input) PointerPoints() ([]int, error) {
	p := in.Points
	switch {
	case len(p) < 2:
		return nil, errors.New("pointer action needs coordinates")
	case in.Kind == Drag && len(p) != 4:
		return nil, errors.New("drag needs four coordinates")
	case in.Kind == Wheel && len(p) != 3:
		return nil, errors.New("wheel needs three values")
	}
	return p, nil
}

// DefaultOperationTimeout bounds each driver operation when no timeout was configured.
const DefaultOperationTimeout = 30 * time.Second
