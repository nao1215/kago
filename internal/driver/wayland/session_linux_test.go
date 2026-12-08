//go:build linux

package wayland

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// silentSway accepts IPC connections, reports each request it reads on
// got and never answers.
func silentSway(t *testing.T) (path string, got <-chan struct{}) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "ipc.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan struct{}, 16)
	background(t, func() error {
		return serve(listener, func(c net.Conn) error {
			for {
				if _, _, err := readIPC(c); err != nil {
					return err
				}
				requests <- struct{}{}
			}
		})
	})
	closing(t, listener.Close)
	return path, requests
}

// returnsWithin runs op and fails the test unless it returns an error
// within two seconds.
func returnsWithin(t *testing.T, op func() error) {
	t.Helper()
	const limit = 2 * time.Second
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- op() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the operation succeeded")
		}
		if elapsed := time.Since(start); elapsed > limit {
			t.Fatalf("the operation returned after %v, want within %v", elapsed, limit)
		}
	case <-time.After(limit + 5*time.Second):
		t.Fatalf("the operation did not return within %v", limit)
	}
}

// Canceling an operation's context wakes a request waiting on sway,
// without waiting for the operation timeout.
func TestBoundedCancelWakesAnIPCRead(t *testing.T) {
	path, got := silentSway(t)
	c, err := dialIPC(path)
	if err != nil {
		t.Fatal(err)
	}
	closing(t, c.close)
	s := &session{ipc: c, timeout: 10 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-got
		cancel()
	}()
	returnsWithin(t, func() error {
		return s.bounded(ctx, func(ctx context.Context) error {
			_, err := s.ipc.tree(ctx)
			return err
		})
	})
}

// Canceling an operation's context wakes a Wayland roundtrip the
// compositor does not answer.
func TestBoundedCancelWakesAWaylandRead(t *testing.T) {
	c, peer := socketPair(t)
	s := &session{wl: newClient(c), timeout: 10 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		if _, err := peer.Read(make([]byte, 64)); err == nil {
			cancel()
		}
	}()
	returnsWithin(t, func() error { return s.bounded(ctx, s.wl.roundtrip) })
}

// A compositor that stops reading does not hold a Wayland write past the
// operation's deadline. A full socket first takes part of a request, which
// fails as a short write; the next operation's write then waits for room.
func TestBoundedDeadlineEndsABlockedWaylandWrite(t *testing.T) {
	c, _ := socketPair(t)
	s := &session{wl: newClient(c), timeout: 200 * time.Millisecond}
	long := strings.Repeat("x", 60000)
	fill := func(context.Context) error {
		for {
			if err := s.wl.c.send(displayID, displaySync, (&args{}).string(long)); err != nil {
				return err
			}
		}
	}
	if err := s.bounded(context.Background(), fill); err == nil {
		t.Fatal("filling the socket succeeded")
	}
	returnsWithin(t, func() error { return s.bounded(context.Background(), fill) })
}

// A sway that accepts the subscription's connection and never answers
// does not hold New past its startup timeout.
func TestSubscribeHonoursItsTimeout(t *testing.T) {
	path, _ := silentSway(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var err error
	returnsWithin(t, func() error {
		var c *ipc
		if c, _, err = subscribe(ctx, path, make(chan struct{}, 1)); err == nil {
			return errors.Join(errors.New("subscribed without an answer"), c.close())
		}
		return err
	})
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("subscribe failed with %v, want its timeout", err)
	}
}

// When a loop that signals Changes ends, as when sway's IPC connection
// drops, Changes closes once every loop ended and later operations fail
// with the reason.
func TestEndedLoopClosesChangesAndFailsOperations(t *testing.T) {
	s := &session{timeout: time.Second, changes: make(chan struct{}, 1)}
	other := make(chan struct{})
	s.watch(func() error { return errors.New("sway window events: EOF") }, func() error {
		<-other
		return errors.New("output damage: closed")
	})
	// The loop ends on its own goroutine; retry until bounded sees it.
	give := time.Now().Add(5 * time.Second)
	err := s.bounded(context.Background(), func(context.Context) error { return nil })
	for ; err == nil; err = s.bounded(context.Background(), func(context.Context) error { return nil }) {
		if time.Now().After(give) {
			t.Fatal("operations still succeed after the window events ended")
		}
		runtime.Gosched()
	}
	if !strings.Contains(err.Error(), "sway window events: EOF") {
		t.Fatalf("the operation failed with %v, want the ended loop's reason", err)
	}
	select {
	case <-s.changes:
		t.Fatal("Changes closed while a loop still ran")
	default:
	}
	close(other)
	select {
	case _, ok := <-s.changes:
		if ok {
			t.Fatal("Changes delivered a change instead of closing")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Changes did not close after every loop ended")
	}
}
