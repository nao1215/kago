//go:build linux

package wayland

import (
	"context"
	"errors"
	"image"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linuxhost"
	"github.com/nao1215/kago/internal/wlwire"
)

// compositorPair returns a Wayland client connection and the accepted
// socket of a listener that plays the compositor.
func compositorPair(t *testing.T) (*wlwire.Conn, *net.UnixConn) {
	t.Helper()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(t.TempDir(), "wayland-0"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	closing(t, listener.Close)
	c, err := wlwire.Dial("", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	closing(t, c.Close)
	peer, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	closing(t, peer.Close)
	return c, peer
}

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
	s := &session{Host: linuxhost.Host{Timeout: 10 * time.Second}, ipc: c}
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
	c, peer := compositorPair(t)
	s := &session{Host: linuxhost.Host{Timeout: 10 * time.Second}, wl: wlwire.NewClient(c)}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		if _, err := peer.Read(make([]byte, 64)); err == nil {
			cancel()
		}
	}()
	returnsWithin(t, func() error { return s.bounded(ctx, s.wl.Roundtrip) })
}

// A compositor that stops reading does not hold a Wayland write past the
// operation's deadline. A full socket first takes part of a request, which
// breaks the connection; the next operation then fails at once.
func TestBoundedDeadlineEndsABlockedWaylandWrite(t *testing.T) {
	c, _ := compositorPair(t)
	s := &session{Host: linuxhost.Host{Timeout: 200 * time.Millisecond}, wl: wlwire.NewClient(c)}
	long := strings.Repeat("x", 60000)
	fill := func(context.Context) error {
		for {
			if err := s.wl.C.Send(wlwire.DisplayID, wlwire.DisplaySync, (&wlwire.Args{}).String(long)); err != nil {
				return err
			}
		}
	}
	if err := s.bounded(context.Background(), fill); err == nil {
		t.Fatal("filling the socket succeeded")
	}
	returnsWithin(t, func() error { return s.bounded(context.Background(), fill) })
	if err := s.bounded(context.Background(), fill); !errors.Is(err, wlwire.ErrBroken) {
		t.Fatalf("an operation after the partial write failed with %v, want wlwire.ErrBroken", err)
	}
}

// A Wayland write that the end of the operation's context stops reports
// that end, as an interrupted read does: a caller whose wait expired, such
// as the wait for a first paint, tells it from a broken connection by the
// context's error.
func TestBoundedWriteStoppedByTheContextReportsIt(t *testing.T) {
	for name, test := range map[string]struct {
		timeout time.Duration
		ctx     func() (context.Context, context.CancelFunc)
		want    error
	}{
		"caller deadline": {timeout: 10 * time.Second, ctx: func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 50*time.Millisecond)
		}, want: context.DeadlineExceeded},
		"operation timeout": {timeout: 50 * time.Millisecond, ctx: func() (context.Context, context.CancelFunc) {
			return context.WithCancel(context.Background())
		}, want: context.DeadlineExceeded},
		"caller cancel": {timeout: 10 * time.Second, ctx: func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(50*time.Millisecond, cancel)
			return ctx, cancel
		}, want: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := compositorPair(t)
			s := &session{Host: linuxhost.Host{Timeout: test.timeout}, wl: wlwire.NewClient(c)}
			ctx, cancel := test.ctx()
			defer cancel()
			// The writes go on after the context ended until the socket's
			// deadline stops one, as a capture under way when its wait expires.
			write := func(ctx context.Context) error {
				<-ctx.Done()
				for {
					if err := s.wl.C.Send(wlwire.DisplayID, wlwire.DisplaySync, (&wlwire.Args{}).Uint(2)); err != nil {
						return err
					}
				}
			}
			var err error
			returnsWithin(t, func() error {
				err = s.bounded(ctx, write)
				return err
			})
			if !errors.Is(err, test.want) {
				t.Fatalf("the stopped write failed with %v, want %v", err, test.want)
			}
		})
	}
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
	s := &session{Host: linuxhost.Host{Timeout: time.Second}, loops: watchLoops{changes: make(chan struct{}, 1)}}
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
	case <-s.loops.changes:
		t.Fatal("Changes closed while a loop still ran")
	default:
	}
	close(other)
	select {
	case _, ok := <-s.loops.changes:
		if ok {
			t.Fatal("Changes delivered a change instead of closing")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Changes did not close after every loop ended")
	}
}

// Inspect names the addressed window, its geometry, the focus and the
// pointer under the X11 driver's keys, and reports a window that left the
// tree instead of waiting for it.
func TestInspectReportsTheAddressedWindowAndPointer(t *testing.T) {
	app := startProcess(t, "sleep", "60")
	sway := &swayState{}
	main := window(10, app.PID(), "main", false, 0, 0, 640, 400)
	dialog := window(11, app.PID(), "dialog", true, 100, 50, 200, 100)
	sway.set(main, dialog)
	s := fakeSession(t, sway, app, 2*time.Second)
	ctx := context.Background()
	if err := s.SelectWindow(ctx, driver.Active); err != nil {
		t.Fatal(err)
	}
	s.dev = &inputDevices{at: image.Pt(130, 70), moved: true}
	state, err := s.Inspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"subject_window": int64(10), "window": int64(11), "window_exists": true, "window_title": "dialog", "input_focus": int64(11), "client_size": []int{200, 100}, "origin": []int{100, 50}, "pointer_root": []int{130, 70}, "pointer_client": []int{30, 20}}
	for key, value := range want {
		if !reflect.DeepEqual(state[key], value) {
			t.Errorf("%s = %#v, want %#v", key, state[key], value)
		}
	}
	if windows, ok := state["application_windows"].([]map[string]any); !ok || len(windows) != 2 {
		t.Errorf("application_windows = %#v", state["application_windows"])
	}
	sway.set(main)
	start := time.Now()
	state, err = s.Inspect(ctx)
	if err != nil || state["window_exists"] != false || state["input_focus"] != int64(0) || state["pointer_client"] != nil {
		t.Fatalf("after the dialog closed Inspect returned %v, %v", state, err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Inspect waited %v for a window that left", elapsed)
	}
}

// TestDependencyDiagnosticListsAllMissing checks that the Wayland driver,
// like the X11 one, needs Mesa's software Vulkan driver beside sway and names
// both when both are missing.
func TestDependencyDiagnosticListsAllMissing(t *testing.T) {
	err := checkDependencies(func(string) error { return errors.New("missing") }, "")
	for _, text := range []string{"KGO4004", "sway", "mesa-vulkan-drivers"} {
		if err == nil || !strings.Contains(err.Error(), text) {
			t.Fatalf("missing %q: %v", text, err)
		}
	}
	if err := checkDependencies(func(string) error { return nil }, "lvp_icd.json"); err != nil {
		t.Fatal(err)
	}
}

// TestApplicationEnvironmentPinsSoftwareVulkan checks that an application's
// own VK_ICD_FILENAMES cannot replace the software driver.
func TestApplicationEnvironmentPinsSoftwareVulkan(t *testing.T) {
	s := &session{icd: "/lvp_icd.json"}
	env := s.applicationEnvironment(map[string]string{"VK_ICD_FILENAMES": "/radeon_icd.json"})
	var got []string
	for _, entry := range env {
		if strings.HasPrefix(entry, "VK_ICD_FILENAMES=") {
			got = append(got, entry)
		}
	}
	if len(got) != 1 || got[0] != "VK_ICD_FILENAMES=/lvp_icd.json" {
		t.Fatalf("VK_ICD_FILENAMES entries %q", got)
	}
}
