//go:build linux

package linux

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/nao1215/kago/internal/process"
)

func TestCard32s(t *testing.T) {
	value := make([]byte, 9)
	xgb.Put32(value, 7)
	xgb.Put32(value[4:], 0xffffffff)
	if got := card32s(value); len(got) != 2 || got[0] != 7 || got[1] != 0xffffffff {
		t.Fatalf("card32s = %v", got)
	}
	if got := card32s(nil); len(got) != 0 {
		t.Fatalf("card32s(nil) = %v", got)
	}
}

// TestStopFollowsTheApplicationALauncherLeft proves Stop waits for, signals
// and reports the processes a launcher left in its group after it exited: the
// grace covers them, and a signal sent to them is reported.
func TestStopFollowsTheApplicationALauncherLeft(t *testing.T) {
	for _, test := range []struct {
		name, application, signal string
		exits                     bool
	}{
		{name: "exits within the grace", application: "sleep 0.3; touch exited", exits: true},
		{name: "ends on SIGTERM", application: "exec sleep 30", signal: "SIGTERM"},
		{name: "ignores SIGTERM", application: "trap '' TERM; while :; do sleep 0.05; done", signal: "SIGTERM, then SIGKILL"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			// The launcher starts the application in its process group and exits.
			child, err := process.Start(context.Background(), "sh", []string{"-c", "sh -c \"$0\" >/dev/null 2>&1 & exit 0", test.application}, os.Environ(), dir, process.NewLog(), ownedProcess())
			if err != nil {
				t.Fatal(err)
			}
			<-child.Done()
			s := &session{app: child}
			exit, err := s.Stop(context.Background(), 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if exit.Signal != test.signal {
				t.Fatalf("signal %q, want %q", exit.Signal, test.signal)
			}
			if _, err := os.Stat(filepath.Join(dir, "exited")); (err == nil) != test.exits {
				t.Fatalf("application finished its work: %v, want %t", err, test.exits)
			}
			if err := syscall.Kill(-child.PID(), 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("process group survived Stop: %v", err)
			}
		})
	}
}

// stalledDisplay listens for one X11 client, completes the connection setup
// and then reads requests without ever answering, as a server that another
// client grabbed or that stopped responding does. It returns the client's
// end of an established connection.
func stalledDisplay(t *testing.T) net.Conn {
	t.Helper()
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "X0"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	})
	served := make(chan error, 1)
	go func() { served <- serveStalled(listener) }()
	t.Cleanup(func() {
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	client, err := net.Dial("unix", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// Runs before the wait for the server: a failed test may not close it.
	t.Cleanup(func() {
		if err := ignoreClosed(client.Close()); err != nil {
			t.Error(err)
		}
	})
	return client
}

// serveStalled accepts one client, answers its connection setup and reads its
// requests until it disconnects.
func serveStalled(listener net.Listener) (err error) {
	server, err := listener.Accept()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, ignoreClosed(server.Close())) }()
	request := make([]byte, 12)
	if _, err := io.ReadFull(server, request); err != nil {
		return err
	}
	// The authorization name and data follow, each padded to four bytes.
	auth := xgb.Pad(int(xgb.Get16(request[6:]))) + xgb.Pad(int(xgb.Get16(request[8:])))
	if _, err := io.ReadFull(server, make([]byte, auth)); err != nil {
		return err
	}
	// Success, protocol 11.0, and four units of setup data holding the
	// resource ID base and mask.
	reply := make([]byte, 8+16)
	reply[0] = 1
	xgb.Put16(reply[2:], 11)
	xgb.Put16(reply[6:], 4)
	xgb.Put32(reply[12:], 0x00200000)
	xgb.Put32(reply[16:], 0x001fffff)
	if _, err := server.Write(reply); err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, server)
	return err
}

// TestStalledDisplayEndsWithinTheDeadline proves an operation blocked on an X
// server that never answers returns soon after its deadline with an error
// that says so, having ended the display session, and that Close returns
// although the event loop's connection never answers.
func TestStalledDisplayEndsWithinTheDeadline(t *testing.T) {
	socket := stalledDisplay(t)
	conn, err := xgb.NewConnNet(socket)
	if err != nil {
		t.Fatal(err)
	}
	compositor, err := process.Start(context.Background(), "sleep", []string{"30"}, os.Environ(), "", process.NewLog(), ownedProcess())
	if err != nil {
		t.Fatal(err)
	}
	s := &session{conn: conn, socket: socket, timeout: 200 * time.Millisecond, compositor: compositor, root: 1, changes: make(chan struct{}, 1), pongs: make(chan uint32, 4), log: process.NewLog(), appLog: process.NewLog(), runtime: t.TempDir(), eventsDone: make(chan struct{})}
	go s.events()
	inspected := make(chan error, 1)
	go func() { _, err := s.Inspect(context.Background()); inspected <- err }()
	select {
	case err := <-inspected:
		if err == nil || !strings.Contains(err.Error(), "did not answer") {
			t.Fatalf("stalled request: %v", err)
		}
		// Ending the session stopped the compositor, and Xwayland with it.
		if compositor.Running() {
			t.Fatal("the stalled display session is still running")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("an X request outlived its operation deadline")
	}
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close blocked on the stalled display")
	}
	if err := syscall.Kill(-compositor.PID(), 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("compositor survived Close: %v", err)
	}
}
