package kit

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
)

// app is an application whose processes exit when exited closes, or never.
type app struct {
	exited  chan struct{}
	stopped bool
	code    int
	crash   string
}

func (a *app) AwaitExit(ctx context.Context) bool {
	select {
	case <-a.exited:
		return true
	case <-ctx.Done():
		return false
	}
}

func (a *app) Stop() (terminated, killed bool, err error) {
	a.stopped = true
	select {
	case <-a.exited:
		return false, false, nil
	default:
		return true, false, nil
	}
}

func (a *app) Ended(terminated, _ bool) (string, int, string) {
	if terminated {
		return "SIGTERM", 0, ""
	}
	return "", a.code, a.crash
}

func running() *app { return &app{exited: make(chan struct{})} }

func TestStopWithoutApplication(t *testing.T) {
	exit, err := Stop(context.Background(), (*app)(nil), 0, "close", func() (int, error) {
		t.Fatal("asked a missing application to close")
		return 0, nil
	})
	if err != nil || exit != (driver.Exit{}) {
		t.Fatalf("Stop returned %+v, %v", exit, err)
	}
}

// An application no window of which accepted the request is stopped at once,
// and the exit names the request and grace it would have had.
func TestStopUnrequested(t *testing.T) {
	began := time.Now()
	exit, err := Stop(context.Background(), running(), 0, "close", func() (int, error) { return 0, nil })
	if err != nil {
		t.Fatal(err)
	}
	want := driver.Exit{Signal: "SIGTERM", Unrequested: true, Request: "close", Grace: closeGrace}
	if exit != want {
		t.Fatalf("Stop returned %+v, want %+v", exit, want)
	}
	if elapsed := time.Since(began); elapsed >= closeGrace {
		t.Fatalf("Stop waited %v without a request", elapsed)
	}
}

// A failed request is returned with the request named and nothing stopped.
func TestStopRequestFailure(t *testing.T) {
	a := running()
	failure := errors.New("no display")
	exit, err := Stop(context.Background(), a, 0, "close", func() (int, error) { return 0, failure })
	if !errors.Is(err, failure) || exit.Request != "close" || exit.Signal != "" || a.stopped {
		t.Fatalf("Stop returned %+v, %v; stopped %t", exit, err, a.stopped)
	}
}

// An application that ends itself within the grace reports its own status.
func TestStopReportsOwnStatus(t *testing.T) {
	a := &app{exited: make(chan struct{}), code: 3}
	close(a.exited)
	exit, err := Stop(context.Background(), a, time.Minute, "", nil)
	if err != nil || exit != (driver.Exit{Code: 3}) {
		t.Fatalf("Stop returned %+v, %v; want code 3", exit, err)
	}
}
