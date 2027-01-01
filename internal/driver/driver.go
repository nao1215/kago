// Package driver defines the platform boundary used by the engine.
package driver

import (
	"context"
	"errors"
	"image"
	"sync/atomic"
	"time"

	"github.com/nao1215/kago/internal/gui"
)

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

// Driver owns one isolated display and the application running in it.
type Driver interface {
	// Launch starts the application and discovers its window.
	Launch(context.Context, App) error
	// Exec runs a command beside the application, with the environment
	// Launch gives an application and without looking for a window, and
	// returns its combined output once it exited. When the context ends
	// first, Exec stops the command and the processes it started.
	Exec(context.Context, App) ([]byte, error)
	// Resize sets the subject client size in logical pixels, confirms the
	// result and keeps that size for replacement subjects until Launch.
	Resize(ctx context.Context, width, height int) error
	// Input delivers one action to the discovered window.
	Input(context.Context, gui.Input) error
	// SetClipboard replaces what the clipboard of the display holds, as a
	// copy in another application does. Once it returns, a paste gets c. It
	// stays when the application restarts, until something else is copied.
	SetClipboard(context.Context, Clipboard) error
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
	SelectWindow(context.Context, gui.Window) error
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
	return gui.DefaultOperationTimeout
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
