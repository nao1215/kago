//go:build linux

package wayland

import (
	"bytes"
	"io"
	"net"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"pgregory.net/rapid"
)

// socketPair returns a client conn and the raw peer socket that plays the compositor.
func socketPair(t *testing.T) (*conn, *net.UnixConn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	wrap := func(fd int) *net.UnixConn {
		file := os.NewFile(uintptr(fd), "pair")
		defer file.Close()
		c, err := net.FileConn(file)
		if err != nil {
			t.Fatal(err)
		}
		return c.(*net.UnixConn)
	}
	client, peer := wrap(fds[0]), wrap(fds[1])
	t.Cleanup(func() { _ = peer.Close() })
	c := newConn(client)
	t.Cleanup(func() { _ = c.close() })
	return c, peer
}

func frame(sender uint32, opcode uint16, body []byte) []byte {
	out := order.AppendUint32(nil, sender)
	out = order.AppendUint32(out, uint32(headerSize+len(body))<<16|uint32(opcode))
	return append(out, body...)
}

func TestConn_SendEncodesHeaderAndPaddedArguments(t *testing.T) {
	c, peer := socketPair(t)
	if err := c.send(7, 3, (&args{}).uint(5).int(-2).string("abc").array([]byte{9})); err != nil {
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
	body = append(order.AppendUint32(body, 1), 9, 0, 0, 0)
	want := frame(7, 3, body)
	if len(want) != 32 {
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
	defer r.Close()
	defer w.Close()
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
	defer sent.Close()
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
	err := c.send(2, 0, (&args{}).array(make([]byte, maxMessage)))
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
	go func() {
		_, _ = peer.Write(stream[:5])
		_, _ = peer.Write(stream[5:])
	}()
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
	_ = peer.Close()
	if _, err := c.read(); err == nil {
		t.Fatal("read succeeded after the compositor closed the connection")
	}
}

func TestConn_ReadRejectsSizeBelowHeader(t *testing.T) {
	c, peer := socketPair(t)
	bad := order.AppendUint32(nil, 3)
	bad = order.AppendUint32(bad, 4<<16)
	go func() { _, _ = peer.Write(bad) }()
	if _, err := c.read(); err == nil || !strings.Contains(err.Error(), "shorter than its header") {
		t.Fatalf("got %v, want a header size error", err)
	}
}

func TestConn_TakeFDKeepsArrivalOrder(t *testing.T) {
	c, peer := socketPair(t)
	var files []*os.File
	for range 2 {
		f, err := os.CreateTemp(t.TempDir(), "fd")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		files = append(files, f)
	}
	msg := frame(5, 0, nil)
	if _, _, err := peer.WriteMsgUnix(msg, unix.UnixRights(int(files[0].Fd()), int(files[1].Fd())), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.read(); err != nil {
		t.Fatal(err)
	}
	for i, want := range files {
		got, err := c.takeFD()
		if err != nil {
			t.Fatal(err)
		}
		if !sameFile(t, got, want) {
			t.Fatalf("descriptor %d is not the one sent in that position", i)
		}
		_ = got.Close()
	}
	if _, err := c.takeFD(); err == nil {
		t.Fatal("takeFD invented a descriptor")
	}
}

func sameFile(t *testing.T, a, b *os.File) bool {
	t.Helper()
	sa, err := a.Stat()
	if err != nil {
		t.Fatal(err)
	}
	sb, err := b.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(sa, sb)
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
		data := rapid.SliceOfN(rapid.Byte(), 0, 40).Draw(t, "data")
		a := (&args{}).uint(u).int(i).string(s).array(data)
		if len(a.b)%4 != 0 {
			t.Fatalf("arguments are %d bytes, not 32-bit aligned", len(a.b))
		}
		r := reader{b: a.b}
		if r.uint() != u || r.int() != i || r.string() != s || !bytes.Equal(r.bytes(), data) || r.err != nil || len(r.b) != 0 {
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
		r := reader{b: order.AppendUint32(nil, uint32(fixedFrom(tc.in)))}
		_ = r.fixed()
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
