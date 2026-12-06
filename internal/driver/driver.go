// Package driver defines the platform boundary used by the engine.
package driver

import (
	"context"
	"fmt"
	"image"
	"time"
)

const (
	// MaxSide is the largest client width or height in logical pixels.
	MaxSide = 8192
	// MaxPixels bounds the client area, and so every captured or approved frame.
	MaxPixels = 32_000_000
)

// CheckSize accepts dimensions in 1..MaxSide whose area is at most MaxPixels.
func CheckSize(width, height int) error {
	if width < 1 || height < 1 || width > MaxSide || height > MaxSide || int64(width)*int64(height) > MaxPixels {
		return fmt.Errorf("dimensions must be in 1..%d and at most %d pixels, got %dx%d", MaxSide, MaxPixels, width, height)
	}
	return nil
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

// App describes a launch after scenario variable expansion.
type App struct {
	// WindowTitle filters initial and replacement subject titles; empty accepts any title.
	WindowTitle string
	// Command is the executable path.
	Command string
	// Args contains arguments without shell interpretation.
	Args []string
	// Env contains application environment overrides.
	Env map[string]string
	// Dir is the application's working directory.
	Dir string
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
	// Modifiers holds keys pressed throughout the action.
	Modifiers []string
}

// Driver owns one isolated display and the application running in it.
type Driver interface {
	// Launch starts the application and discovers its window.
	Launch(context.Context, App) error
	// Resize fixes the client area in logical pixels.
	Resize(context.Context, int, int) error
	// Input delivers one action to the discovered window.
	Input(context.Context, Input) error
	// Capture returns owned RGBA pixels within the client bounds, including owned overlapping windows.
	Capture(context.Context) (*image.RGBA, error)
	// Changes signals that pixels may have changed; closure means the driver stopped.
	Changes() <-chan struct{}
	// Memory returns resident bytes for the launched process tree, excluding the compositor.
	Memory(context.Context) (uint64, error)
	// Close stops and reaps resources owned by this driver.
	Close() error
}

// Factory creates a fresh isolated driver for a worker scenario.
type Factory func(context.Context, int, int) (Driver, error)

// Inspector exposes optional driver state for a requested debug trace.
type Inspector interface {
	// Inspect records input routing and display state without changing it.
	Inspect(context.Context) (map[string]any, error)
}

// WindowSelector supports explicit step-local client selection without changing the scenario subject.
type WindowSelector interface {
	// SelectWindow selects subject (also the empty default) or the currently active application client.
	SelectWindow(context.Context, Window) error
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
