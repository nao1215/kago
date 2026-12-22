// Package driver defines the platform boundary used by the engine.
package driver

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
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
// Each key is a named key or one character.
func ParseChord(text string) ([]string, error) {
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
			key := string(mod.Resolve(runtime.GOOS))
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

// App describes a launch after scenario variable expansion.
type App struct {
	// WindowTitle filters initial and replacement subject titles; empty accepts any title.
	WindowTitle string
	// Command is the program the engine resolved from the spec's command.
	Command string
	// Args are passed to Command as they are.
	Args []string
	// Env contains application environment overrides.
	Env map[string]string
	// Dir is the application's working directory.
	Dir string
	// Verbatim starts Command as process.Options.Verbatim describes.
	Verbatim bool
}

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

// Driver owns one isolated display and the application running in it.
type Driver interface {
	// Launch starts the application and discovers its window.
	Launch(context.Context, App) error
	// Exec runs a command beside the application, with the environment
	// Launch gives an application and without looking for a window, and
	// returns its combined output once it exited. When the context ends
	// first, Exec stops the command and the processes it started.
	Exec(context.Context, App) ([]byte, error)
	// Input delivers one action to the discovered window.
	Input(context.Context, Input) error
	// AwaitInputRead returns once the application has read every input event
	// delivered before the call, or at once when the driver cannot tell for
	// this application. A busy application can read input later than the
	// quiet interval of a settling wait, which then accepts the frame from
	// before the input.
	AwaitInputRead(context.Context) error
	// ActiveClient identifies the window the window manager has activated, 0
	// for none. Toolkits repaint after an activation change, so the engine
	// fences and settles again when it changed while settling.
	ActiveClient() uint64
	// SelectWindow selects subject (also the empty default) or the currently
	// active application client for one step, without changing the
	// scenario subject. Selecting the subject does not wait for it to map;
	// selecting the active client waits for one other than the subject.
	//
	// The subject keeps its identity while it exists: a subject that is
	// only hidden, such as a main window a wizard replaces for a while, is
	// not replaced, and operations that need it wait for it to map again.
	// Only a subject that is gone is replaced, by an application client
	// whose title matches App.WindowTitle. A selected client that is gone
	// or hidden, such as a dialog the application closed, returns the step
	// to the subject.
	SelectWindow(context.Context, Window) error
	// Capture returns owned RGBA pixels within the client bounds, including
	// owned overlapping windows. It addresses the client SelectWindow chose,
	// or the subject once that client is gone. It waits for the client to
	// map, unless the context comes from WithoutWindowWait: then a client
	// that is not mapped returns ErrWindowUnavailable at once. It fails once
	// the application exited without the client.
	Capture(context.Context) (*image.RGBA, error)
	// Changes signals that pixels may have changed; closure means the driver stopped.
	Changes() <-chan struct{}
	// Memory returns resident bytes for the launched process tree, excluding
	// the compositor. It returns ErrExited once none of its processes runs.
	Memory(context.Context) (uint64, error)
	// Output returns what the application wrote to its standard output and
	// error since the session started, and a channel that receives a value
	// after it writes more.
	Output() (string, <-chan struct{})
	// Stop ends the application before Close, so it can exit cleanly. It
	// waits for the application's processes to exit: the launched process
	// and the processes the driver owns with it, so a launcher that exited
	// does not end the wait. A descendant that left the owned tree, such as
	// one that started a new session, is neither awaited nor signaled. With
	// quit zero the driver first asks the application to close its windows
	// and waits its own grace, reported in Exit; otherwise the engine already
	// asked the application to quit and quit bounds the wait. An application
	// still running after the wait, or with no window that accepts the
	// driver's request, is terminated, and killed one second later. A driver
	// that cannot wait for the exit returns errors.ErrUnsupported; the engine
	// then fails a scenario with app.quit and leaves the rest to Close.
	Stop(ctx context.Context, quit time.Duration) (Exit, error)
	// Close stops and reaps resources owned by this driver.
	Close() error
}

// Factory creates a fresh isolated driver for a worker scenario.
type Factory func(context.Context, int, int) (Driver, error)

// Inspector exposes driver state for a requested debug trace. It stays
// optional: only --debug-steps reads it, and a driver without it records an
// empty state instead of failing the scenario.
type Inspector interface {
	// Inspect records input routing and display state without changing it.
	Inspect(context.Context) (map[string]any, error)
}

// Scaled is a driver that captures at a display scale other than 100%.
// The engine reads the scale once, after the factory made the driver, and
// converts masks and the expected capture size with it and keeps the
// approved images apart; a driver without it captures logical pixels. The
// driver checks that the display keeps the scale while it runs.
type Scaled interface {
	// Scale is the display scale the driver's captures are at.
	Scale() Scale
}

// FrameWatcher is a driver that samples the captured frame between the
// engine's captures. It stays optional: a driver without it, or whose
// samples are not exact, leaves the engine to compare its own captures.
//
// A change notification alone may come without a visible change, so the
// engine compares a capture with the one before it. Two captures can still
// show the same frame across a change and its reversal: an animation
// between two frames looks still to captures one period apart. The count
// tells the engine that its samples saw the frame change in between.
type FrameWatcher interface {
	// FrameCounter exposes the cumulative sample count for this session.
	// The driver increments it for differing pixels, window geometry or a
	// sampling gap. Observers only load it. Nil means there is no counter.
	FrameCounter() *atomic.Uint64
}

// Poster is a driver whose Input prepares before it sends the action, such
// as finding the addressed window and bringing it to the front, and reports
// when the sending began. A recorded input's latency starts there: the
// preparation waits on the system, not on the application, and a macOS
// runner once stalled it for 300 ms. It stays optional: without it, the
// latency starts when the engine calls Input.
type Poster interface {
	// Posted returns when the last Input began sending the action, and
	// false when that Input did not reach it.
	Posted() (time.Time, bool)
}

// Recorder keeps one event of a driver, such as how long a sample of the
// windows took or where it moved the pointer, for the flight recording the
// engine writes next to the report when a step fails.
type Recorder func(kind string, detail map[string]any)

// Recordable is a driver that reports its own events to a Recorder. It
// stays optional: the engine records its calls of every driver.
type Recordable interface {
	// Record makes the driver report its events to r from now on.
	Record(r Recorder)
}

// Recording is embedded by a driver that reports its own events: it makes
// the driver Recordable, and Event reports to the Recorder given, if any.
// Its methods are safe for use by the driver's goroutines.
type Recording struct {
	recorder atomic.Pointer[Recorder]
}

// Record makes Event report to r from now on.
func (g *Recording) Record(r Recorder) { g.recorder.Store(&r) }

// Event reports one event to the Recorder, if one was given.
func (g *Recording) Event(kind string, detail map[string]any) {
	if r := g.recorder.Load(); r != nil {
		(*r)(kind, detail)
	}
}

// Exit tells how an application ended when the driver stopped it.
type Exit struct {
	// Signal names the signals the driver had to send, such as "SIGTERM" or
	// "SIGTERM, then SIGKILL"; empty when the application exited on its own.
	Signal string
	// Unrequested reports that no window accepted the driver's close request,
	// so the driver signaled the application without waiting.
	Unrequested bool
	// Request names the close request the driver sent, in the platform's
	// terms; empty when the engine had asked the application to quit.
	Request string
	// Grace is how long the driver waited after its close request.
	Grace time.Duration
	// Code is the exit status of the launched process when it exited before
	// the driver sent a signal, even when the driver then signaled processes
	// it left; 0 otherwise.
	Code int
	// Crash names the signal that ended the launched process before the
	// driver sent one, such as "SIGSEGV", even when the driver then signaled
	// processes it left; empty otherwise.
	Crash string
}

// DefaultOperationTimeout bounds each driver operation when no timeout was configured.
const DefaultOperationTimeout = 30 * time.Second

type timeoutKey struct{}

// WithOperationTimeout sets per-operation limits without bounding owned process lifetimes.
func WithOperationTimeout(ctx context.Context, timeout time.Duration) context.Context {
	return context.WithValue(ctx, timeoutKey{}, timeout)
}

// OperationTimeout returns the configured driver limit, or DefaultOperationTimeout.
func OperationTimeout(ctx context.Context) time.Duration {
	if timeout, ok := ctx.Value(timeoutKey{}).(time.Duration); ok && timeout > 0 {
		return timeout
	}
	return DefaultOperationTimeout
}

// ErrWindowUnavailable reports a capture under WithoutWindowWait of a
// selected client that is not mapped, such as a subject a wizard hid.
var ErrWindowUnavailable = errors.New("the selected window is not mapped")

// ErrExited reports a Memory sample that found none of the application's
// processes: the application exited, which a scenario may have asked for.
var ErrExited = errors.New("the application's processes have exited")

// Exited reports that the application exited while a driver operation
// waited for one of its windows: text says what was missing and exit is the
// application's exit status, nil when unknown. The error is ErrExited, so
// the engine can tell an application that quit from a broken driver.
func Exited(text string, exit error) error { return exitedError{text, exit} }

type exitedError struct {
	text string
	exit error
}

// Error is the text, then the exit status when known.
func (e exitedError) Error() string {
	if e.exit == nil {
		return e.text
	}
	return e.text + ": " + e.exit.Error()
}

// Unwrap makes the error ErrExited and the exit status.
func (e exitedError) Unwrap() []error { return []error{ErrExited, e.exit} }

type noWindowWaitKey struct{}

// WithoutWindowWait makes Capture report ErrWindowUnavailable instead of
// waiting for the selected client to map. A trace frame uses it: it records
// the step and must not hold the scenario for a window the step hid.
func WithoutWindowWait(ctx context.Context) context.Context {
	return context.WithValue(ctx, noWindowWaitKey{}, true)
}

// WaitsForWindow reports whether Capture may wait for the selected client to
// map: false under WithoutWindowWait.
func WaitsForWindow(ctx context.Context) bool {
	skip, ok := ctx.Value(noWindowWaitKey{}).(bool)
	return !ok || !skip
}
