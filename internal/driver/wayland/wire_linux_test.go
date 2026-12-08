//go:build linux

package wayland

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"pgregory.net/rapid"
)

// closing closes with close when the test ends; closing something the
// test already closed is not an error.
func closing(t testing.TB, close func() error) {
	t.Helper()
	t.Cleanup(func() {
		if err := close(); err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	})
}

// background runs f on its own goroutine and reports its error when the
// test ends, after f returned.
func background(t testing.TB, f func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	t.Cleanup(func() {
		if err := <-done; err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.EOF) {
			t.Error(err)
		}
	})
}

// socketPair returns a client conn and the raw peer socket that plays the compositor.
func socketPair(t *testing.T) (*conn, *net.UnixConn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	wrap := func(fd int) *net.UnixConn {
		file := os.NewFile(uintptr(fd), "pair")
		c, err := net.FileConn(file)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			t.Fatal(err)
		}
		u, ok := c.(*net.UnixConn)
		if !ok {
			t.Fatalf("socket pair end is a %T", c)
		}
		return u
	}
	client, peer := wrap(fds[0]), wrap(fds[1])
	closing(t, peer.Close)
	c := newConn(client)
	closing(t, c.close)
	return c, peer
}

func frame(sender uint32, opcode uint16, body []byte) []byte {
	out := order.AppendUint32(nil, sender)
	// #nosec G115 -- Test frames are a few bytes long.
	out = order.AppendUint32(out, uint32(headerSize+len(body))<<16|uint32(opcode))
	return append(out, body...)
}

func TestConn_SendEncodesHeaderAndPaddedArguments(t *testing.T) {
	c, peer := socketPair(t)
	if err := c.send(7, 3, (&args{}).uint(5).int(-2).string("abc")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 64)
	n, err := peer.Read(got)
	if err != nil {
		t.Fatal(err)
	}
	body := order.AppendUint32(nil, 5)
	body = order.AppendUint32(body, 0xfffffffe)
	body = append(order.AppendUint32(body, 4), 'a', 'b', 'c', 0)
	want := frame(7, 3, body)
	if len(want) != 24 {
		t.Fatalf("expected frame is %d bytes", len(want))
	}
	if !bytes.Equal(got[:n], want) {
		t.Fatalf("wire bytes\n got %v\nwant %v", got[:n], want)
	}
}

func TestConn_SendPassesDescriptors(t *testing.T) {
	c, peer := socketPair(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	closing(t, r.Close)
	closing(t, w.Close)
	if err := c.send(2, 0, (&args{}).uint(1).fd(int(w.Fd()))); err != nil {
		t.Fatal(err)
	}
	buf, oob := make([]byte, 64), make([]byte, unix.CmsgSpace(4))
	_, oobn, _, _, err := peer.ReadMsgUnix(buf, oob)
	if err != nil {
		t.Fatal(err)
	}
	fds := receivedFDs(oob[:oobn])
	if len(fds) != 1 {
		t.Fatalf("got %d descriptors, want 1", len(fds))
	}
	sent := os.NewFile(uintptr(fds[0]), "sent")
	closing(t, sent.Close)
	if _, err := sent.WriteString("x"); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 1)
	if _, err := io.ReadFull(r, got); err != nil || got[0] != 'x' {
		t.Fatalf("the descriptor does not reach the pipe: %q %v", got, err)
	}
}

func TestConn_SendRejectsOversizedRequest(t *testing.T) {
	c, _ := socketPair(t)
	err := c.send(2, 0, (&args{}).string(strings.Repeat("x", maxMessage)))
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("got %v, want a size error", err)
	}
}

// Events split across reads and several events in one read decode the same.
func TestConn_ReadReassemblesSplitAndJoinedEvents(t *testing.T) {
	c, peer := socketPair(t)
	first := frame(3, 1, (&args{}).uint(10).string("hello").b)
	second := frame(4, 0, nil)
	stream := append(append([]byte(nil), first...), second...)
	background(t, func() error {
		if _, err := peer.Write(stream[:5]); err != nil {
			return err
		}
		_, err := peer.Write(stream[5:])
		return err
	})
	msg, err := c.read()
	if err != nil {
		t.Fatal(err)
	}
	r := reader{b: msg.body}
	if msg.sender != 3 || msg.opcode != 1 || r.uint() != 10 || r.string() != "hello" || r.err != nil {
		t.Fatalf("first event decoded as %+v (%v)", msg, r.err)
	}
	msg, err = c.read()
	if err != nil || msg.sender != 4 || len(msg.body) != 0 {
		t.Fatalf("second event decoded as %+v, %v", msg, err)
	}
}

func TestConn_ReadReportsClosedCompositor(t *testing.T) {
	c, peer := socketPair(t)
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.read(); err == nil {
		t.Fatal("read succeeded after the compositor closed the connection")
	}
}

func TestConn_ReadRejectsSizeBelowHeader(t *testing.T) {
	c, peer := socketPair(t)
	bad := order.AppendUint32(nil, 3)
	bad = order.AppendUint32(bad, 4<<16)
	background(t, func() error {
		_, err := peer.Write(bad)
		return err
	})
	if _, err := c.read(); err == nil || !strings.Contains(err.Error(), "shorter than its header") {
		t.Fatalf("got %v, want a header size error", err)
	}
}

// Descriptors the compositor sends are closed on arrival, not leaked.
func TestConn_ReadClosesReceivedDescriptors(t *testing.T) {
	c, peer := socketPair(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	closing(t, r.Close)
	if _, _, err := peer.WriteMsgUnix(frame(5, 0, nil), unix.UnixRights(int(w.Fd())), nil); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.read(); err != nil {
		t.Fatal(err)
	}
	// With every write end closed, the read end reports end of file.
	if n, err := r.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("the received descriptor is still open: n=%d err=%v", n, err)
	}
}

func TestReader_RejectsTruncatedArguments(t *testing.T) {
	for name, body := range map[string][]byte{
		"short uint":            {1, 2},
		"string past message":   order.AppendUint32(nil, 9),
		"unterminated string":   append(order.AppendUint32(nil, 3), 'a', 'b', 'c', 0),
		"array length overflow": order.AppendUint32(nil, 0xffffffff),
	} {
		t.Run(name, func(t *testing.T) {
			r := reader{b: body}
			_ = r.string()
			if r.err == nil {
				t.Fatal("decoding succeeded")
			}
		})
	}
}

func TestReader_NullStringIsEmpty(t *testing.T) {
	r := reader{b: order.AppendUint32(nil, 0)}
	if got := r.string(); got != "" || r.err != nil {
		t.Fatalf("got %q, %v", got, r.err)
	}
}

// Every encoded argument list decodes back to the same values.
func TestArgs_RoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		u := rapid.Uint32().Draw(t, "u")
		i := rapid.Int32().Draw(t, "i")
		s := rapid.StringMatching(`[^\x00]{0,40}`).Draw(t, "s")
		a := (&args{}).uint(u).int(i).string(s)
		if len(a.b)%4 != 0 {
			t.Fatalf("arguments are %d bytes, not 32-bit aligned", len(a.b))
		}
		r := reader{b: a.b}
		// #nosec G115 -- The wire stores a signed argument as its two's complement.
		if r.uint() != u || int32(r.uint()) != i || r.string() != s || r.err != nil || len(r.b) != 0 {
			t.Fatalf("round trip lost a value (%v)", r.err)
		}
	})
}

func TestFixedFrom_ClampsAndRounds(t *testing.T) {
	for _, tc := range []struct {
		in   float64
		want int32
	}{{1, 256}, {-1.5, -384}, {0.001, 0}, {1e12, 1<<31 - 1}, {-1e12, -1 << 31}} {
		if got := fixedFrom(tc.in); got != tc.want {
			t.Errorf("fixedFrom(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// Decoding arbitrary bytes never panics and never reads past the message.
func FuzzConnDecode(f *testing.F) {
	f.Add(frame(1, 0, (&args{}).uint(1).string("wl_seat").uint(7).b))
	f.Add([]byte{1, 0, 0, 0, 0, 0, 4, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		c := &conn{in: data}
		for range 64 {
			msg, ok, err := c.decode()
			if err != nil || !ok {
				return
			}
			r := reader{b: msg.body}
			for r.err == nil && len(r.b) > 0 {
				_ = r.string()
			}
		}
	})
}
