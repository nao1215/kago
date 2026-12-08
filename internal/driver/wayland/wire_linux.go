//go:build linux

// Package wayland runs applications on a private headless sway session and
// drives them through Wayland protocols and sway's IPC.
package wayland

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// The wire format is the one every Wayland connection uses: a message is an
// 8-byte header (sender object id, then size<<16|opcode) followed by 32-bit
// aligned arguments, in host byte order. File descriptors travel beside the
// bytes as SCM_RIGHTS ancillary data, in argument order.

const (
	headerSize = 8
	// maxMessage is the largest message the protocol can describe: the size
	// field has 16 bits.
	maxMessage = 1<<16 - 1
	// maxFDs bounds the descriptors one read accepts; libwayland sends at
	// most 28 per sendmsg.
	maxFDs = 28
	// displayID is the wl_display object every connection starts with.
	displayID = 1
)

var order = binary.NativeEndian

// message is one decoded event addressed to a client object.
type message struct {
	sender uint32
	opcode uint16
	body   []byte
}

// conn is one client connection. Sends may come from several goroutines;
// reads belong to a single reader.
type conn struct {
	socket *net.UnixConn
	sendMu sync.Mutex
	// nextID is the last object id handed out; clients allocate from 2 up.
	idMu   sync.Mutex
	nextID uint32
	free   []uint32
	in     []byte
	fds    []int
}

func newConn(socket *net.UnixConn) *conn {
	return &conn{socket: socket, nextID: displayID}
}

// dial connects to the socket named by name inside runtimeDir.
func dial(runtimeDir, name string) (*conn, error) {
	addr := &net.UnixAddr{Name: name, Net: "unix"}
	if len(name) == 0 || name[0] != '/' {
		addr.Name = runtimeDir + "/" + name
	}
	socket, err := net.DialUnix("unix", nil, addr)
	if err != nil {
		return nil, fmt.Errorf("connect to Wayland display: %w", err)
	}
	return newConn(socket), nil
}

// newID allocates a client object id, reusing ids the server released.
func (c *conn) newID() uint32 {
	c.idMu.Lock()
	defer c.idMu.Unlock()
	if n := len(c.free); n > 0 {
		id := c.free[n-1]
		c.free = c.free[:n-1]
		return id
	}
	c.nextID++
	return c.nextID
}

// release returns an id after the server's wl_display.delete_id.
func (c *conn) release(id uint32) {
	c.idMu.Lock()
	defer c.idMu.Unlock()
	c.free = append(c.free, id)
}

// args builds the argument bytes of one request.
type args struct {
	b   []byte
	fds []int
}

func (a *args) uint(v uint32) *args {
	a.b = order.AppendUint32(a.b, v)
	return a
}

func (a *args) int(v int32) *args { return a.uint(uint32(v)) }

func (a *args) string(s string) *args {
	a.uint(uint32(len(s) + 1))
	a.b = append(a.b, s...)
	a.b = append(a.b, 0)
	a.pad()
	return a
}

func (a *args) array(data []byte) *args {
	a.uint(uint32(len(data)))
	a.b = append(a.b, data...)
	a.pad()
	return a
}

func (a *args) fd(fd int) *args {
	a.fds = append(a.fds, fd)
	return a
}

func (a *args) pad() {
	for len(a.b)%4 != 0 {
		a.b = append(a.b, 0)
	}
}

// send writes one request. The descriptors in a are sent with it and stay
// owned by the caller.
func (c *conn) send(object uint32, opcode uint16, a *args) error {
	if a == nil {
		a = &args{}
	}
	size := headerSize + len(a.b)
	if size > maxMessage {
		return fmt.Errorf("wayland request of %d bytes exceeds %d", size, maxMessage)
	}
	frame := make([]byte, headerSize, size)
	order.PutUint32(frame[0:], object)
	order.PutUint32(frame[4:], uint32(size)<<16|uint32(opcode))
	frame = append(frame, a.b...)
	var oob []byte
	if len(a.fds) > 0 {
		oob = unix.UnixRights(a.fds...)
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	n, oobn, err := c.socket.WriteMsgUnix(frame, oob, nil)
	if err != nil {
		return fmt.Errorf("wayland write: %w", err)
	}
	if n != len(frame) || oobn != len(oob) {
		return fmt.Errorf("wayland write: short write %d of %d bytes", n, len(frame))
	}
	return nil
}

// read returns the next complete event, reading the socket as needed.
func (c *conn) read() (message, error) {
	for {
		if msg, ok, err := c.decode(); ok || err != nil {
			return msg, err
		}
		if err := c.fill(); err != nil {
			return message{}, err
		}
	}
}

// decode takes one complete message from the buffer.
func (c *conn) decode() (message, bool, error) {
	if len(c.in) < headerSize {
		return message{}, false, nil
	}
	word := order.Uint32(c.in[4:])
	size := int(word >> 16)
	if size < headerSize {
		return message{}, false, fmt.Errorf("wayland event of %d bytes is shorter than its header", size)
	}
	if len(c.in) < size {
		return message{}, false, nil
	}
	msg := message{sender: order.Uint32(c.in), opcode: uint16(word), body: append([]byte(nil), c.in[headerSize:size]...)}
	c.in = c.in[size:]
	return msg, true, nil
}

func (c *conn) fill() error {
	buf := make([]byte, 4096)
	oob := make([]byte, unix.CmsgSpace(maxFDs*4))
	n, oobn, _, _, err := c.socket.ReadMsgUnix(buf, oob)
	if oobn > 0 {
		c.fds = append(c.fds, receivedFDs(oob[:oobn])...)
	}
	if err != nil {
		return fmt.Errorf("wayland read: %w", err)
	}
	if n == 0 {
		return errors.New("wayland read: the compositor closed the connection")
	}
	c.in = append(c.in, buf[:n]...)
	return nil
}

func receivedFDs(oob []byte) []int {
	messages, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return nil
	}
	var fds []int
	for _, m := range messages {
		rights, err := unix.ParseUnixRights(&m)
		if err == nil {
			fds = append(fds, rights...)
		}
	}
	return fds
}

// takeFD returns the oldest descriptor received and not yet taken. An event
// with an fd argument takes it while it is decoded, so descriptors match
// events in order.
func (c *conn) takeFD() (*os.File, error) {
	if len(c.fds) == 0 {
		return nil, errors.New("wayland event carries a descriptor that did not arrive")
	}
	fd := c.fds[0]
	c.fds = c.fds[1:]
	return os.NewFile(uintptr(fd), "wayland-fd"), nil
}

// close closes the socket and any descriptors nobody took.
func (c *conn) close() error {
	for _, fd := range c.fds {
		_ = unix.Close(fd)
	}
	c.fds = nil
	return c.socket.Close()
}

// reader decodes the arguments of one event in order.
type reader struct {
	b   []byte
	err error
}

func (r *reader) uint() uint32 {
	if r.err != nil {
		return 0
	}
	if len(r.b) < 4 {
		r.err = errors.New("wayland event is shorter than its arguments")
		return 0
	}
	v := order.Uint32(r.b)
	r.b = r.b[4:]
	return v
}

func (r *reader) int() int32 { return int32(r.uint()) }

// fixed decodes a 24.8 signed fixed-point number.
func (r *reader) fixed() float64 { return float64(r.int()) / 256 }

func (r *reader) bytes() []byte {
	n := r.uint()
	if r.err != nil {
		return nil
	}
	padded := (uint64(n) + 3) &^ 3
	if padded > uint64(len(r.b)) {
		r.err = errors.New("wayland event argument runs past the message")
		return nil
	}
	data := r.b[:n]
	r.b = r.b[padded:]
	return data
}

// string decodes a string argument; the null string decodes as "".
func (r *reader) string() string {
	data := r.bytes()
	if len(data) == 0 {
		return ""
	}
	if data[len(data)-1] != 0 {
		r.err = errors.New("wayland string argument is not terminated")
		return ""
	}
	return string(data[:len(data)-1])
}

// fixedFrom encodes v as 24.8 fixed point, clamped to its range.
func fixedFrom(v float64) int32 {
	scaled := math.Round(v * 256)
	return int32(max(math.MinInt32, min(math.MaxInt32, scaled)))
}
