// Package driver defines the platform boundary used by the engine.
package driver

import (
	"context"
	"image"
)

// App describes a launch after scenario variable expansion.
type App struct {
	// Command is the executable path.
	Command string
	// Args contains arguments without shell interpretation.
	Args []string
	// Env contains application environment overrides.
	Env map[string]string
	// Dir is the application's working directory.
	Dir string
	// Width is the client width in logical pixels.
	Width int
	// Height is the client height in logical pixels.
	Height int
}

// Input describes an action in logical client coordinates.
type Input struct {
	// Button selects the pointer button for clicks.
	Button string
	// Count selects one or two clicks; zero defaults to one.
	Count int
	// Kind names the input operation.
	Kind string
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
