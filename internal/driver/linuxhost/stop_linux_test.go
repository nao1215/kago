//go:build linux

package linuxhost

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
)

// start runs a shell script in a process group Stop owns.
func start(t *testing.T, script string) *process.Child {
	t.Helper()
	child, err := process.Start(context.Background(), "sh", []string{"-c", script}, os.Environ(), "", process.NewLog(), OwnedProcess())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, _, err := child.Stop(); err != nil {
			t.Error(err)
		}
	})
	return child
}

func TestStopWithoutApplication(t *testing.T) {
	exit, err := Stop(context.Background(), nil, 0, "close", func() (int, error) {
		t.Fatal("asked a missing application to close")
		return 0, nil
	})
	if err != nil || exit != (driver.Exit{}) {
		t.Fatalf("Stop returned %+v, %v", exit, err)
	}
}

// An application no window of which accepted the request is signaled at
// once, and the exit names the request and grace it would have had.
func TestStopUnrequested(t *testing.T) {
	app := start(t, "sleep 60")
	began := time.Now()
	exit, err := Stop(context.Background(), app, 0, "close", func() (int, error) { return 0, nil })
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

// A failed request is returned with the request named and nothing signaled.
func TestStopRequestFailure(t *testing.T) {
	app := start(t, "sleep 60")
	failure := errors.New("no display")
	exit, err := Stop(context.Background(), app, 0, "close", func() (int, error) { return 0, failure })
	if !errors.Is(err, failure) || exit.Request != "close" || exit.Signal != "" {
		t.Fatalf("Stop returned %+v, %v", exit, err)
	}
	if !app.Running() {
		t.Fatal("Stop signaled after a failed request")
	}
}

// An application that ends itself within the grace reports its own status:
// the exit code, or the signal that crashed it.
func TestStopReportsOwnStatus(t *testing.T) {
	exit, err := Stop(context.Background(), start(t, "exit 3"), time.Minute, "", nil)
	if err != nil || exit != (driver.Exit{Code: 3}) {
		t.Fatalf("Stop returned %+v, %v; want code 3", exit, err)
	}
	exit, err = Stop(context.Background(), start(t, "kill -SEGV $$"), time.Minute, "", nil)
	if err != nil || exit != (driver.Exit{Crash: "SIGSEGV"}) {
		t.Fatalf("Stop returned %+v, %v; want the SIGSEGV crash", exit, err)
	}
}

func TestGone(t *testing.T) {
	if Gone(nil) {
		t.Fatal("a missing application counts as gone")
	}
	app := start(t, "exit 0")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !app.AwaitExit(ctx) || !Gone(app) {
		t.Fatal("an exited application is not gone")
	}
}
