package driver

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestGuardReturnsResult passes a prompt answer through.
func TestGuardReturnsResult(t *testing.T) {
	g := NewGuard("test service", 2)
	got, err := Call(context.Background(), g, func() int { return 7 })
	if err != nil || got != 7 {
		t.Fatalf("Call = %d, %v", got, err)
	}
}

// TestGuardGivesUpOnAHungCall stops waiting at the deadline, keeps the
// hung call's slot until it returns, and refuses new calls while every
// slot is held by a hung one.
func TestGuardGivesUpOnAHungCall(t *testing.T) {
	g := NewGuard("test service", 1)
	release := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := Call(ctx, g, func() int { <-release; return 1 }); !errors.Is(err, ErrNoAnswer) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hung call: %v", err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel2()
	ran := false
	if _, err := Call(ctx2, g, func() int { ran = true; return 2 }); !errors.Is(err, ErrNoAnswer) || ran {
		t.Fatalf("call while the slot is held: ran %t, %v", ran, err)
	}
	close(release)
	// The slot frees once the hung call returns; a call without a deadline waits for it.
	if got, err := Call(context.Background(), g, func() int { return 3 }); err != nil || got != 3 {
		t.Fatalf("call after the hung one returned: %d, %v", got, err)
	}
}
