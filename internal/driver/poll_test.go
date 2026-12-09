package driver

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPoll(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	if err := Poll(canceled, time.Hour, func() (bool, error) { calls++; return true, nil }, nil); err != nil || calls != 1 {
		t.Fatalf("satisfied check after the deadline: err=%v calls=%d", err, calls)
	}
	failure := errors.New("query failed")
	if err := Poll(context.Background(), time.Hour, func() (bool, error) { return false, failure }, nil); !errors.Is(err, failure) {
		t.Fatalf("check error lost: %v", err)
	}
	if err := Poll(canceled, time.Hour, func() (bool, error) { return false, nil }, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expiry without a wrapper: %v", err)
	}
	wrapped := Poll(canceled, time.Hour, func() (bool, error) { return false, nil }, func(err error) error { return errors.Join(failure, err) })
	if !errors.Is(wrapped, failure) || !errors.Is(wrapped, context.Canceled) {
		t.Fatalf("expiry wrapper not applied: %v", wrapped)
	}
	calls = 0
	if err := Poll(context.Background(), time.Millisecond, func() (bool, error) { calls++; return calls == 3, nil }, nil); err != nil || calls != 3 {
		t.Fatalf("poll stopped early: err=%v calls=%d", err, calls)
	}
}

func TestPause(t *testing.T) {
	if err := Pause(context.Background(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Pause(canceled, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("Pause after the end of ctx: %v", err)
	}
}
