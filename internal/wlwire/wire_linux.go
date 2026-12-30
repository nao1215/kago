//go:build linux

// Package wlwire speaks the Wayland wire protocol over a Unix socket in pure
// Go: it frames requests, decodes events and passes file descriptors. The
// interface names, opcodes and argument layouts a caller uses are written by
// hand where they are used.
package wlwire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"sync"

	"golang.org/x/sys/unix"
)

// The wire format is the one every Wayland connection uses: a message is an
// 8-byte header (sender object id, then size<<16|opcode) followed by 32-bit
// aligned arguments, in host byte order. File descriptors travel beside the
// bytes as SCM_RIGHTS ancillary data, in argument order.

const (
	// headerSize is the length of a message header.
	headerSize = 8
	// maxMessage is the largest message the protocol can describe: the
	// size field has 16 bits.
	maxMessage = 1<<16 - 1
	// maxFDs bounds the descriptors one read accepts; libwayland sends at
	// most 28 per sendmsg.
	maxFDs = 28
	// DisplayID is the wl_display object every connection starts with.
	DisplayID = 1
)

// byteOrder is the byte order of the wire: the host's.
var byteOrder = binary.NativeEndian

// ErrBroken reports a connection whose byte stream lost its framing: a
// request was written in part, so the compositor would read every later
// request from the middle of a message.
var ErrBroken = errors.New("the Wayland connection broke after a partial write")

// Message is one decoded event addressed to a client object.
type Message struct {
	// Sender is the object the event is addressed to.
	Sender uint32
	// Opcode is the event's position within its interface.
	Opcode uint16
	// Body holds the encoded arguments.
	Body []byte
}

// Conn is one client connection. Sends may come from several goroutines;
// reads belong to a single reader.
type Conn struct {
	socket *net.UnixConn
	sendMu sync.Mutex
	// broken is set once a send wrote part of a request.
	broken bool
	// nextID is the last object id handed out; clients allocate from 2 up.
	idMu   sync.Mutex
	nextID uint32
	free   []uint32
	in     []byte
	// keepFDs queues received descriptors for TakeFD instead of closing
	// them on arrival; fdMu guards fds, which the reader fills.
	keepFDs bool
	fdMu    sync.Mutex
	fds     []int
}

// NewConn wraps a connected socket.
func NewConn(socket *net.UnixConn) *Conn {
	return &Conn{socket: socket, nextID: DisplayID}
}

// Dial connects to the socket named by name inside runtimeDir, or to name
// itself when it is an absolute path.
func Dial(runtimeDir, name string) (*Conn, error) {
	addr := &net.UnixAddr{Name: name, Net: "unix"}
	if len(name) == 0 || name[0] != '/' {
		addr.Name = runtimeDir + "/" + name
	}
	socket, err := net.DialUnix("unix", nil, addr)
	if err != nil {
		return nil, fmt.Errorf("connect to Wayland display: %w", err)
	}
	return NewConn(socket), nil
}

// Socket is the connection's socket, for deadlines.
func (c *Conn) Socket() *net.UnixConn { return c.socket }

// KeepFDs makes the connection keep the descriptors events carry until
// TakeFD returns them. Without it they are closed on arrival, for a client
// that binds no object whose events carry one. Call it before the first
// read.
func (c *Conn) KeepFDs() { c.keepFDs = true }

// TakeFD returns the oldest received descriptor, which belongs to the
// descriptor argument of the event being decoded; the caller owns it.
func (c *Conn) TakeFD() (int, error) {
	c.fdMu.Lock()
	defer c.fdMu.Unlock()
	if len(c.fds) == 0 {
		return -1, errors.New("wayland event names a descriptor that did not arrive")
	}
	fd := c.fds[0]
	c.fds = c.fds[1:]
	return fd, nil
}

// NewID allocates a client object id, reusing ids the server released.
func (c *Conn) NewID() uint32 {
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

// Release returns an id after the server's wl_display.delete_id.
func (c *Conn) Release(id uint32) {
	c.idMu.Lock()
	defer c.idMu.Unlock()
	c.free = append(c.free, id)
}

// Args builds the argument bytes of one request.
type Args struct {
	b   []byte
	fds []int
}

// Uint appends an unsigned integer, an object id or a new id.
func (a *Args) Uint(v uint32) *Args {
	a.b = byteOrder.AppendUint32(a.b, v)
	return a
}

// Int appends v in two's complement, as the wire format stores it.
func (a *Args) Int(v int32) *Args {
	// #nosec G115 -- The wire format stores a signed argument as its 32-bit two's complement.
	return a.Uint(uint32(v))
}

// String appends a string with its terminating null and padding.
func (a *Args) String(s string) *Args {
	// #nosec G115 -- Send rejects a request over maxMessage bytes, so the length fits.
	a.Uint(uint32(len(s) + 1))
	a.b = append(a.b, s...)
	a.b = append(a.b, 0)
	a.pad()
	return a
}

// FD appends a descriptor; it travels beside the bytes.
func (a *Args) FD(fd int) *Args {
	a.fds = append(a.fds, fd)
	return a
}

// Bytes returns the encoded arguments.
func (a *Args) Bytes() []byte { return a.b }

func (a *Args) pad() {
	for len(a.b)%4 != 0 {
		a.b = append(a.b, 0)
	}
}

// Send writes one request. The descriptors in a are sent with it and stay
// owned by the caller. A request written in part, as when a deadline ends
// the write, leaves the stream without framing: the connection is broken
// from then on and every later Send fails with ErrBroken at once. A request
// of which nothing was written leaves the connection usable.
func (c *Conn) Send(object uint32, opcode uint16, a *Args) error {
	if a == nil {
		a = &Args{}
	}
	size := headerSize + len(a.b)
	if size > maxMessage {
		return fmt.Errorf("wayland request of %d bytes exceeds %d", size, maxMessage)
	}
	frame := make([]byte, headerSize, size)
	byteOrder.PutUint32(frame[0:], object)
	byteOrder.PutUint32(frame[4:], uint32(size)<<16|uint32(opcode))
	frame = append(frame, a.b...)
	var oob []byte
	if len(a.fds) > 0 {
		oob = unix.UnixRights(a.fds...)
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.broken {
		return ErrBroken
	}
	n, oobn, err := c.socket.WriteMsgUnix(frame, oob, nil)
	if n > 0 && (n != len(frame) || oobn != len(oob)) {
		c.broken = true
		return errors.Join(fmt.Errorf("%w: wrote %d of %d bytes", ErrBroken, n, len(frame)), err)
	}
	if err != nil {
		return fmt.Errorf("wayland write: %w", err)
	}
	return nil
}

// Read returns the next complete event, reading the socket as needed.
func (c *Conn) Read() (Message, error) {
	for {
		if msg, ok, err := c.decode(); ok || err != nil {
			return msg, err
		}
		if err := c.fill(); err != nil {
			return Message{}, err
		}
	}
}

// Buffered reports whether a complete event of an earlier socket read waits
// in the buffer: the next Read returns it without reading the socket. A
// client that dispatches what one read brought tells by it where that ends.
func (c *Conn) Buffered() bool {
	if len(c.in) < headerSize {
		return false
	}
	return len(c.in) >= int(byteOrder.Uint32(c.in[4:])>>16)
}

// decode takes one complete message from the buffer.
func (c *Conn) decode() (Message, bool, error) {
	if len(c.in) < headerSize {
		return Message{}, false, nil
	}
	word := byteOrder.Uint32(c.in[4:])
	size := int(word >> 16)
	if size < headerSize {
		return Message{}, false, fmt.Errorf("wayland event of %d bytes is shorter than its header", size)
	}
	if len(c.in) < size {
		return Message{}, false, nil
	}
	// #nosec G115 -- The low 16 bits of the second header word are the opcode.
	msg := Message{Sender: byteOrder.Uint32(c.in), Opcode: uint16(word), Body: append([]byte(nil), c.in[headerSize:size]...)}
	c.in = c.in[size:]
	return msg, true, nil
}

func (c *Conn) fill() error {
	buf := make([]byte, 4096)
	oob := make([]byte, unix.CmsgSpace(maxFDs*4))
	n, oobn, _, _, err := c.socket.ReadMsgUnix(buf, oob)
	var closeErr error
	for _, fd := range receivedFDs(oob[:oobn]) {
		if c.keepFDs {
			c.fdMu.Lock()
			c.fds = append(c.fds, fd)
			c.fdMu.Unlock()
			continue
		}
		closeErr = errors.Join(closeErr, unix.Close(fd))
	}
	if err != nil {
		return errors.Join(fmt.Errorf("wayland read: %w", err), closeErr)
	}
	if closeErr != nil {
		return closeErr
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

// Close closes the socket and every descriptor still queued.
func (c *Conn) Close() error {
	c.fdMu.Lock()
	failures := make([]error, 0, len(c.fds)+1)
	for _, fd := range c.fds {
		failures = append(failures, unix.Close(fd))
	}
	c.fds = nil
	c.fdMu.Unlock()
	return errors.Join(append(failures, c.socket.Close())...)
}

// Reader decodes the arguments of one event in order. Err holds the first
// decoding failure; later calls return zero values.
type Reader struct {
	// B holds the arguments not decoded yet.
	B []byte
	// Err is the first decoding failure.
	Err error
}

// Uint decodes an unsigned integer or an object id.
func (r *Reader) Uint() uint32 {
	if r.Err != nil {
		return 0
	}
	if len(r.B) < 4 {
		r.Err = errors.New("wayland event is shorter than its arguments")
		return 0
	}
	v := byteOrder.Uint32(r.B)
	r.B = r.B[4:]
	return v
}

// Int decodes a signed integer.
func (r *Reader) Int() int32 {
	// #nosec G115 -- The wire stores a signed argument as its two's complement.
	return int32(r.Uint())
}

// Fixed decodes a 24.8 fixed-point number.
func (r *Reader) Fixed() float64 { return float64(r.Int()) / 256 }

// Bytes decodes an array argument.
func (r *Reader) Bytes() []byte {
	n := r.Uint()
	if r.Err != nil {
		return nil
	}
	padded := (uint64(n) + 3) &^ 3
	if padded > uint64(len(r.B)) {
		r.Err = errors.New("wayland event argument runs past the message")
		return nil
	}
	data := r.B[:n]
	r.B = r.B[padded:]
	return data
}

// String decodes a string argument; the null string decodes as "".
func (r *Reader) String() string {
	data := r.Bytes()
	if len(data) == 0 {
		return ""
	}
	if data[len(data)-1] != 0 {
		r.Err = errors.New("wayland string argument is not terminated")
		return ""
	}
	return string(data[:len(data)-1])
}

// FixedFrom encodes v as 24.8 fixed point, clamped to its range.
func FixedFrom(v float64) int32 {
	scaled := math.Round(v * 256)
	return int32(max(math.MinInt32, min(math.MaxInt32, scaled)))
}
