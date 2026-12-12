package driver

import (
	"context"
	"errors"
	"fmt"
)

// ErrNoAnswer reports a call to a system service that did not return before
// the caller's deadline.
var ErrNoAnswer = errors.New("the system did not answer")

// Guard bounds the calls to a system service that a caller can give up on.
// A call the service never answers blocks its thread for good: on a macOS
// runner (2026-12-12), CGWindowListCopyWindowInfo did not return for 11
// minutes and the whole run hung with it. Through a Guard the caller stops
// waiting at its deadline instead. The abandoned call keeps one of the
// Guard's slots until it returns, and a caller finding every slot taken
// waits for one only until its own deadline, so hung calls hold at most as
// many threads as the Guard has slots.
type Guard struct {
	// name says which service the errors are about.
	name  string
	slots chan struct{}
}

// NewGuard returns a Guard for the service called name with room for n
// calls at once.
func NewGuard(name string, n int) *Guard {
	return &Guard{name: name, slots: make(chan struct{}, n)}
}

// Call runs fn through g and returns its result, or ErrNoAnswer once ctx
// ends before fn returns or before a slot frees.
func Call[T any](ctx context.Context, g *Guard, fn func() T) (T, error) {
	var zero T
	select {
	case g.slots <- struct{}{}:
	case <-ctx.Done():
		return zero, fmt.Errorf("%w: %d calls to %s are still waiting for it: %w", ErrNoAnswer, cap(g.slots), g.name, ctx.Err())
	}
	done := make(chan T, 1)
	go func() {
		defer func() { <-g.slots }()
		done <- fn()
	}()
	select {
	case v := <-done:
		return v, nil
	case <-ctx.Done():
		// A result that arrived at the same moment still counts.
		select {
		case v := <-done:
			return v, nil
		default:
		}
		return zero, fmt.Errorf("%w: %s did not return a call: %w", ErrNoAnswer, g.name, ctx.Err())
	}
}
