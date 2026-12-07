//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jezek/xgb/xproto"
)

func TestAwaitFocusRequiresCompositorAndXFocus(t *testing.T) {
	calls := 0
	err := awaitFocus(context.Background(), 42, noRequest, func() (xproto.Window, xproto.Window, error) {
		calls++
		if calls == 1 {
			return 0, 42, nil
		}
		if calls == 2 {
			return 42, 0, nil
		}
		return 42, 42, nil
	})
	if err != nil || calls != 3 {
		t.Fatal(calls, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := awaitFocus(ctx, 42, noRequest, func() (xproto.Window, xproto.Window, error) { return 0, 42, nil }); err == nil {
		t.Fatal("unfocused window accepted")
	}
}

// A compositor can drop an activation request sent before it maps the client.
func TestAwaitFocusRepeatsRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	requests := 0
	err := awaitFocus(ctx, 42, func() error { requests++; return nil }, func() (xproto.Window, xproto.Window, error) {
		if requests < 3 {
			return 0, 0, nil
		}
		return 42, 42, nil
	})
	if err != nil {
		t.Fatalf("focus after %d requests: %v", requests, err)
	}
	failed := errors.New("request failed")
	if err := awaitFocus(ctx, 42, func() error { return failed }, func() (xproto.Window, xproto.Window, error) { return 0, 0, nil }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
}

// A satisfied condition must not send a request: activating the parent of an
// open dialog would take focus away from the dialog.
func TestRepeatRequestSkipsSatisfiedCondition(t *testing.T) {
	requests := 0
	if err := repeatRequest(context.Background(), func() error { requests++; return nil }, func() (bool, error) { return true, nil }); err != nil || requests != 0 {
		t.Fatal(requests, err)
	}
}

func TestFocusUsesCallerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ready := time.NewTimer(1200 * time.Millisecond)
	defer ready.Stop()
	focused := false
	err := awaitFocus(ctx, 42, noRequest, func() (xproto.Window, xproto.Window, error) {
		select {
		case <-ready.C:
			focused = true
		default:
		}
		if focused {
			return 42, 42, nil
		}
		return 0, 0, nil
	})
	if err != nil {
		t.Fatalf("focus stopped before the caller deadline: %v", err)
	}
}
