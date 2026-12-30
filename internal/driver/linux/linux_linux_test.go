//go:build linux

package linux

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jezek/xgb"

	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
	"github.com/nao1215/kago/internal/gui"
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
		name, application, signal, launcher, crash string
		code                                       int
		exits                                      bool
	}{
		{name: "exits within the grace", application: "sleep 0.3; touch exited", exits: true},
		{name: "ends on SIGTERM", application: "exec sleep 30", signal: "SIGTERM"},
		{name: "ignores SIGTERM", application: "trap '' TERM; while :; do sleep 0.05; done", signal: "SIGTERM, then SIGKILL"},
		// The launched process's own failure survives the cleanup of what it left.
		{name: "launcher fails", application: "exec sleep 30", signal: "SIGTERM", launcher: "exit 3", code: 3},
		{name: "launcher crashes", application: "exec sleep 30", signal: "SIGTERM", launcher: "kill -SEGV $$", crash: "SIGSEGV"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			launcher := test.launcher
			if launcher == "" {
				launcher = "exit 0"
			}
			// The launcher starts the application in its process group and exits.
			child, err := process.Start(context.Background(), "sh", []string{"-c", "sh -c \"$0\" >/dev/null 2>&1 & " + launcher, test.application}, os.Environ(), dir, process.NewLog(), linuxhost.OwnedProcess())
			if err != nil {
				t.Fatal(err)
			}
			<-child.Done()
			s := &session{Host: linuxhost.Host{App: child}}
			exit, err := s.Stop(context.Background(), 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if exit.Signal != test.signal || exit.Code != test.code || exit.Crash != test.crash {
				t.Fatalf("exit %+v, want signal %q, code %d, crash %q", exit, test.signal, test.code, test.crash)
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
		if err := linuxhost.IgnoreClosed(client.Close()); err != nil {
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
	defer func() { err = errors.Join(err, linuxhost.IgnoreClosed(server.Close())) }()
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
	compositor, err := process.Start(context.Background(), "sleep", []string{"30"}, os.Environ(), "", process.NewLog(), linuxhost.OwnedProcess())
	if err != nil {
		t.Fatal(err)
	}
	s := &session{Host: linuxhost.Host{Runtime: t.TempDir(), Timeout: 200 * time.Millisecond, Log: process.NewLog(), AppLog: process.NewLog(), Compositor: compositor}, conn: conn, ending: ending{socket: socket}, root: 1, loop: eventLoop{changes: make(chan struct{}, 1), done: make(chan struct{})}}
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

// fakeRequest is one request a fakeDisplay received.
type fakeRequest struct {
	major, minor byte
	sequence     uint16
	body         []byte
}

// fakeDisplay is an X server for one client that a test scripts. It answers
// the connection setup with keycodes 8 to 255 and no screens, records every
// request, answers GetInputFocus, the round trip that xgb's Check sends, and
// delivers the event of every SendEvent to the client, and
// answers other requests with what respond returns: a reply or an error
// packet whose sequence number it fills in, or nil for none. send writes an
// event to the client.
type fakeDisplay struct {
	conn     *xgb.Conn
	server   net.Conn
	respond  func(fakeRequest) []byte
	mu       sync.Mutex
	requests []fakeRequest
	received chan struct{}
	writeMu  sync.Mutex
}

// newFakeDisplay connects an xgb client to a fakeDisplay and registers the
// extensions kago uses with fixed major opcodes.
func newFakeDisplay(t *testing.T, respond func(fakeRequest) []byte) *fakeDisplay {
	t.Helper()
	client, server := net.Pipe()
	d := &fakeDisplay{server: server, respond: respond, received: make(chan struct{}, 1)}
	served := make(chan error, 1)
	go func() { served <- d.serve() }()
	conn, err := xgb.NewConnNet(client)
	if err != nil {
		t.Fatal(err)
	}
	conn.ExtLock.Lock()
	for name, opcode := range fakeExtensions {
		conn.Extensions[name] = opcode
	}
	conn.ExtLock.Unlock()
	d.conn = conn
	t.Cleanup(func() {
		if err := linuxhost.IgnoreClosed(client.Close()); err != nil {
			t.Error(err)
		}
		if err := <-served; err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
			t.Error(err)
		}
	})
	return d
}

// fakeExtensions are the major opcodes a fakeDisplay gives the extensions.
var fakeExtensions = map[string]byte{"XTEST": 130, "DAMAGE": 131, "Composite": 132, "SHAPE": 133}

func (d *fakeDisplay) serve() (err error) {
	defer func() { err = errors.Join(err, linuxhost.IgnoreClosed(d.server.Close())) }()
	request := make([]byte, 12)
	if _, err := io.ReadFull(d.server, request); err != nil {
		return err
	}
	auth := xgb.Pad(int(xgb.Get16(request[6:]))) + xgb.Pad(int(xgb.Get16(request[8:])))
	if _, err := io.ReadFull(d.server, make([]byte, auth)); err != nil {
		return err
	}
	setup := make([]byte, 40)
	setup[0] = 1
	xgb.Put16(setup[2:], 11)
	xgb.Put16(setup[6:], 8)
	xgb.Put32(setup[12:], 0x00200000)
	xgb.Put32(setup[16:], 0x001fffff)
	xgb.Put16(setup[26:], 0xffff)
	setup[34], setup[35] = 8, 255
	if err := d.write(setup); err != nil {
		return err
	}
	for sequence := uint16(1); ; sequence++ {
		header := make([]byte, 4)
		if _, err := io.ReadFull(d.server, header); err != nil {
			return err
		}
		body := make([]byte, int(xgb.Get16(header[2:]))*4-4)
		if _, err := io.ReadFull(d.server, body); err != nil {
			return err
		}
		r := fakeRequest{major: header[0], minor: header[1], sequence: sequence, body: body}
		d.mu.Lock()
		d.requests = append(d.requests, r)
		d.mu.Unlock()
		select {
		case d.received <- struct{}{}:
		default:
		}
		var response []byte
		if d.respond != nil {
			response = d.respond(r)
		}
		if r.major == 25 { // SendEvent: deliver the event, as to a window of the client.
			event := slices.Clone(r.body[8:40])
			event[0] |= 0x80
			if err := d.write(event); err != nil {
				return err
			}
		}
		if response == nil && r.major == 43 {
			response = make([]byte, 32)
			response[0] = 1
		}
		if response == nil {
			continue
		}
		xgb.Put16(response[2:], sequence)
		if err := d.write(response); err != nil {
			return err
		}
	}
}

func (d *fakeDisplay) write(data []byte) error {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	_, err := d.server.Write(data)
	return err
}

// send writes a 32-byte event to the client.
func (d *fakeDisplay) send(t *testing.T, event []byte) {
	t.Helper()
	if err := d.write(event); err != nil {
		t.Fatal(err)
	}
}

// matching returns the received requests for which keep reports true.
func (d *fakeDisplay) matching(keep func(fakeRequest) bool) []fakeRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []fakeRequest
	for _, r := range d.requests {
		if keep(r) {
			out = append(out, r)
		}
	}
	return out
}

// fakeReply returns a reply packet carrying data after its 8-byte header.
func fakeReply(data []byte) []byte {
	size := max(32, 8+len(data))
	size += (4 - size%4) % 4
	reply := make([]byte, size)
	reply[0] = 1
	// #nosec G115 -- Test replies are a few hundred bytes.
	xgb.Put32(reply[4:], uint32((size-32)/4))
	copy(reply[8:], data)
	return reply
}

// fakeError returns an error packet with the given X error code.
func fakeError(code byte, r fakeRequest) []byte {
	packet := make([]byte, 32)
	packet[1] = code
	packet[10] = r.major
	return packet
}

// TestNewRejectsUnsupportedSize proves a window size outside the frame limits
// fails before a display session is started.
func TestNewRejectsUnsupportedSize(t *testing.T) {
	for _, size := range [][2]int{{0, 240}, {320, -1}, {1 << 20, 240}} {
		want := gui.CheckSize(size[0], size[1])
		if want == nil {
			t.Fatalf("%v is a supported size", size)
		}
		if d, err := New(context.Background(), size[0], size[1]); err == nil || err.Error() != want.Error() {
			if d != nil {
				t.Error(d.Close())
			}
			t.Fatalf("New(%d, %d): %v, want %v", size[0], size[1], err, want)
		}
	}
}

func TestMemoryBeforeLaunchFails(t *testing.T) {
	if _, err := (&session{}).Memory(context.Background()); err == nil {
		t.Fatal("unlaunched sample accepted")
	}
}
