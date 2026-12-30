//go:build linux

package wlwire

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
func socketPair(t *testing.T) (*Conn, *net.UnixConn) {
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
	c := NewConn(client)
	closing(t, c.Close)
	return c, peer
}

func frame(sender uint32, opcode uint16, body []byte) []byte {
	out := byteOrder.AppendUint32(nil, sender)
	// #nosec G115 -- Test frames are a few bytes long.
	out = byteOrder.AppendUint32(out, uint32(headerSize+len(body))<<16|uint32(opcode))
	return append(out, body...)
}

func TestConnSendEncodesHeaderAndPaddedArguments(t *testing.T) {
	c, peer := socketPair(t)
	if err := c.Send(7, 3, (&Args{}).Uint(5).Int(-2).String("abc")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 64)
	n, err := peer.Read(got)
	if err != nil {
		t.Fatal(err)
	}
	body := byteOrder.AppendUint32(nil, 5)
	body = byteOrder.AppendUint32(body, 0xfffffffe)
	body = append(byteOrder.AppendUint32(body, 4), 'a', 'b', 'c', 0)
	want := frame(7, 3, body)
	if len(want) != 24 {
		t.Fatalf("expected frame is %d bytes", len(want))
	}
	if !bytes.Equal(got[:n], want) {
		t.Fatalf("wire bytes\n got %v\nwant %v", got[:n], want)
	}
}

func TestConnSendPassesDescriptors(t *testing.T) {
	c, peer := socketPair(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	closing(t, r.Close)
	closing(t, w.Close)
	if err := c.Send(2, 0, (&Args{}).Uint(1).FD(int(w.Fd()))); err != nil {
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

func TestConnSendRejectsOversizedRequest(t *testing.T) {
	c, _ := socketPair(t)
	err := c.Send(2, 0, (&Args{}).String(strings.Repeat("x", maxMessage)))
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("got %v, want a size error", err)
	}
}

// A request the socket takes only in part breaks the connection: every
// later request fails at once, also after the compositor drained the
// socket, so none is read from the middle of the broken one.
func TestConnSendBreaksAfterAPartialWrite(t *testing.T) {
	c, peer := socketPair(t)
	long := strings.Repeat("x", 60000)
	var err error
	for err == nil {
		err = c.Send(2, 0, (&Args{}).String(long))
	}
	if !errors.Is(err, ErrBroken) || !strings.Contains(err.Error(), "of 60016 bytes") {
		t.Fatalf("filling the socket failed with %v, want a partial write", err)
	}
	background(t, func() error {
		_, err := io.Copy(io.Discard, peer)
		return err
	})
	// Cleanups run last in first: closing the client ends the drain.
	closing(t, c.Close)
	if err := c.Send(2, 0, (&Args{}).Uint(1)); !errors.Is(err, ErrBroken) {
		t.Fatalf("a request after the partial write returned %v, want ErrBroken", err)
	}
}

// Events split across reads and several events in one read decode the same.
func TestConnReadReassemblesSplitAndJoinedEvents(t *testing.T) {
	c, peer := socketPair(t)
	first := frame(3, 1, (&Args{}).Uint(10).String("hello").Bytes())
	second := frame(4, 0, nil)
	stream := append(append([]byte(nil), first...), second...)
	background(t, func() error {
		if _, err := peer.Write(stream[:5]); err != nil {
			return err
		}
		_, err := peer.Write(stream[5:])
		return err
	})
	msg, err := c.Read()
	if err != nil {
		t.Fatal(err)
	}
	r := Reader{B: msg.Body}
	if msg.Sender != 3 || msg.Opcode != 1 || r.Uint() != 10 || r.String() != "hello" || r.Err != nil {
		t.Fatalf("first event decoded as %+v (%v)", msg, r.Err)
	}
	msg, err = c.Read()
	if err != nil || msg.Sender != 4 || len(msg.Body) != 0 {
		t.Fatalf("second event decoded as %+v, %v", msg, err)
	}
}

// Buffered reports a complete event left by the read that brought the one
// before it, and neither a part of an event nor an empty buffer.
func TestConnBufferedTellsWhereAReadEnds(t *testing.T) {
	c, peer := socketPair(t)
	if c.Buffered() {
		t.Fatal("an empty buffer reports an event")
	}
	third := frame(5, 0, (&Args{}).Uint(7).Bytes())
	burst := append(append(frame(3, 0, nil), frame(4, 0, nil)...), third[:headerSize+2]...)
	if _, err := peer.Write(burst); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false} {
		if _, err := c.Read(); err != nil {
			t.Fatal(err)
		}
		if got := c.Buffered(); got != want {
			t.Fatalf("after event %d of the read, Buffered is %t, want %t", i+1, got, want)
		}
	}
	if _, err := peer.Write(third[headerSize+2:]); err != nil {
		t.Fatal(err)
	}
	if msg, err := c.Read(); err != nil || msg.Sender != 5 || c.Buffered() {
		t.Fatalf("the split event read as %+v, %v; Buffered %t", msg, err, c.Buffered())
	}
}

func TestConnReadReportsClosedCompositor(t *testing.T) {
	c, peer := socketPair(t)
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(); err == nil {
		t.Fatal("read succeeded after the compositor closed the connection")
	}
}

func TestConnReadRejectsSizeBelowHeader(t *testing.T) {
	c, peer := socketPair(t)
	bad := byteOrder.AppendUint32(nil, 3)
	bad = byteOrder.AppendUint32(bad, 4<<16)
	background(t, func() error {
		_, err := peer.Write(bad)
		return err
	})
	if _, err := c.Read(); err == nil || !strings.Contains(err.Error(), "shorter than its header") {
		t.Fatalf("got %v, want a header size error", err)
	}
}

// Descriptors the compositor sends are closed on arrival, not leaked.
func TestConnReadClosesReceivedDescriptors(t *testing.T) {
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
	if _, err := c.Read(); err != nil {
		t.Fatal(err)
	}
	// With every write end closed, the read end reports end of file.
	if n, err := r.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("the received descriptor is still open: n=%d err=%v", n, err)
	}
}

// With KeepFDs a received descriptor stays open until TakeFD hands it over,
// and a descriptor that did not arrive is an error.
func TestConnKeepsDescriptorsUntilTaken(t *testing.T) {
	c, peer := socketPair(t)
	c.KeepFDs()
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
	if _, err := c.Read(); err != nil {
		t.Fatal(err)
	}
	fd, err := c.TakeFD()
	if err != nil {
		t.Fatal(err)
	}
	kept := os.NewFile(uintptr(fd), "kept")
	closing(t, kept.Close)
	if _, err := kept.WriteString("x"); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 1)
	if _, err := io.ReadFull(r, got); err != nil || got[0] != 'x' {
		t.Fatalf("the kept descriptor does not reach the pipe: %q %v", got, err)
	}
	if _, err := c.TakeFD(); err == nil {
		t.Fatal("TakeFD returned a descriptor that did not arrive")
	}
}

func TestReaderDecodesSignedAndFixedArguments(t *testing.T) {
	r := Reader{B: (&Args{}).Int(-5).Int(FixedFrom(-1.5)).Int(FixedFrom(2.25)).Bytes()}
	if got := r.Int(); got != -5 {
		t.Fatalf("Int = %d, want -5", got)
	}
	if a, b := r.Fixed(), r.Fixed(); a != -1.5 || b != 2.25 || r.Err != nil {
		t.Fatalf("Fixed = %g, %g (%v), want -1.5, 2.25", a, b, r.Err)
	}
	if got := r.Fixed(); got != 0 || r.Err == nil {
		t.Fatalf("Fixed past the arguments = %g (%v), want an error", got, r.Err)
	}
}

func TestReaderRejectsTruncatedArguments(t *testing.T) {
	for name, body := range map[string][]byte{
		"short uint":            {1, 2},
		"string past message":   byteOrder.AppendUint32(nil, 9),
		"unterminated string":   append(byteOrder.AppendUint32(nil, 3), 'a', 'b', 'c', 0),
		"array length overflow": byteOrder.AppendUint32(nil, 0xffffffff),
	} {
		t.Run(name, func(t *testing.T) {
			r := Reader{B: body}
			_ = r.String()
			if r.Err == nil {
				t.Fatal("decoding succeeded")
			}
		})
	}
}

func TestReaderNullStringIsEmpty(t *testing.T) {
	r := Reader{B: byteOrder.AppendUint32(nil, 0)}
	if got := r.String(); got != "" || r.Err != nil {
		t.Fatalf("got %q, %v", got, r.Err)
	}
}

// Every encoded argument list decodes back to the same values.
func TestArgsRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		u := rapid.Uint32().Draw(t, "u")
		i := rapid.Int32().Draw(t, "i")
		s := rapid.StringMatching(`[^\x00]{0,40}`).Draw(t, "s")
		a := (&Args{}).Uint(u).Int(i).String(s)
		if len(a.b)%4 != 0 {
			t.Fatalf("arguments are %d bytes, not 32-bit aligned", len(a.b))
		}
		r := Reader{B: a.b}
		// #nosec G115 -- The wire stores a signed argument as its two's complement.
		if r.Uint() != u || int32(r.Uint()) != i || r.String() != s || r.Err != nil || len(r.B) != 0 {
			t.Fatalf("round trip lost a value (%v)", r.Err)
		}
	})
}

func TestFixedFromClampsAndRounds(t *testing.T) {
	for _, tc := range []struct {
		in   float64
		want int32
	}{{1, 256}, {-1.5, -384}, {0.001, 0}, {1e12, 1<<31 - 1}, {-1e12, -1 << 31}} {
		if got := FixedFrom(tc.in); got != tc.want {
			t.Errorf("FixedFrom(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// Decoding arbitrary bytes never panics and never reads past the message.
func FuzzConnDecode(f *testing.F) {
	f.Add(frame(1, 0, (&Args{}).Uint(1).String("wl_seat").Uint(7).Bytes()))
	f.Add([]byte{1, 0, 0, 0, 0, 0, 4, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		c := &Conn{in: data}
		for range 64 {
			msg, ok, err := c.decode()
			if err != nil || !ok {
				return
			}
			r := Reader{B: msg.Body}
			for r.Err == nil && len(r.B) > 0 {
				_ = r.String()
			}
		}
	})
}
