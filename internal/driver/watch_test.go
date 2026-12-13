package driver

import (
	"context"
	"errors"
	"testing"
)

// watchKey keys the value TestWatchStopClosesChanges passes to the sampling.
type watchKey struct{}

// TestWatchStopClosesChanges stops a sampling that runs until its context
// ends: Stop returns after Changes closed, and the cancellation sends no
// signal of its own.
func TestWatchStopClosesChanges(t *testing.T) {
	w := NewWatch()
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), watchKey{}, "kept"))
	cancel()
	var value any
	w.Start(ctx, func(ctx context.Context) error {
		value = ctx.Value(watchKey{})
		<-ctx.Done()
		return ctx.Err()
	})
	w.Stop()
	if value != "kept" {
		t.Fatalf("the sampling's context lost ctx's values: %v", value)
	}
	if _, open := <-w.Changes(); open {
		t.Fatal("Changes held a signal after Stop")
	}
}

// TestWatchEndSignalsChanges ends a sampling on its own: Changes holds one
// signal, then closes, and a signal pending before stays the only one.
func TestWatchEndSignalsChanges(t *testing.T) {
	w := NewWatch()
	w.Notify()
	w.Notify()
	w.Start(context.Background(), func(context.Context) error { return errors.New("sampling failed") })
	w.Stop()
	if _, open := <-w.Changes(); !open {
		t.Fatal("Changes closed without the pending signal")
	}
	if _, open := <-w.Changes(); open {
		t.Fatal("Changes held a second signal")
	}

	w = NewWatch()
	w.Start(context.Background(), func(context.Context) error { return nil })
	w.Stop()
	if _, open := <-w.Changes(); !open {
		t.Fatal("a sampling that ended did not signal Changes")
	}
}
