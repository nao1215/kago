//go:build linux

package wayland

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
	"github.com/nao1215/kago/internal/wlwire"
)

// sway's IPC frames every message as the 6-byte magic "i3-ipc", the payload
// length and the message type as 32-bit host-order integers, then the
// payload. Replies carry the request's type; events set the high bit.
const (
	ipcMagic      = "i3-ipc"
	ipcHeaderSize = len(ipcMagic) + 8
	// ipcMaxPayload bounds one reply; a tree of a few hundred windows is
	// well under a megabyte.
	ipcMaxPayload = 64 << 20
	// Retain at most one small GET_TREE reply per connection.
	maxCachedTreeBytes = 64 << 10

	ipcRunCommand = 0
	ipcSubscribe  = 2
	ipcGetTree    = 4

	ipcEventFlag   = 1 << 31
	ipcEventWindow = ipcEventFlag | 3
)

// ipc is a request-reply connection to sway. Requests are serialized by
// the caller. A request that fails, as one that ran out of time, leaves its
// reply or part of it unread, so it drops the connection: the next request
// dials again instead of reading the stale reply.
type ipc struct {
	path string
	// mu guards socket and closed.
	mu     sync.Mutex
	socket net.Conn
	closed bool
	// Tree requests are serialized. Callers only read the cached nodes.
	treeReply []byte
	treeRoot  node
}

func dialIPC(path string) (*ipc, error) {
	c := &ipc{path: path}
	if _, err := c.connection(); err != nil {
		return nil, err
	}
	return c, nil
}

// connection returns the open connection, dialing one when there is none.
func (c *ipc) connection() (net.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, net.ErrClosed
	}
	if c.socket != nil {
		return c.socket, nil
	}
	socket, err := net.Dial("unix", c.path)
	if err != nil {
		return nil, fmt.Errorf("connect to sway IPC: %w", err)
	}
	c.socket = socket
	return socket, nil
}

// drop closes socket when it is still the open connection.
func (c *ipc) drop(socket net.Conn) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.socket != socket {
		return nil
	}
	c.socket = nil
	return linuxhost.IgnoreClosed(socket.Close())
}

// interrupt wakes a request waiting on sway: its read or write fails at
// once.
func (c *ipc) interrupt() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.socket == nil {
		return nil
	}
	return linuxhost.IgnoreClosed(c.socket.SetDeadline(time.Now()))
}

// close closes the connection; later requests fail.
func (c *ipc) close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.socket == nil {
		return nil
	}
	err := c.socket.Close()
	c.socket = nil
	return err
}

func writeIPC(w io.Writer, kind uint32, payload []byte) error {
	frame := make([]byte, 0, ipcHeaderSize+len(payload))
	frame = append(frame, ipcMagic...)
	// #nosec G115 -- kago's requests are sway commands of a few hundred bytes.
	size := uint32(len(payload))
	frame = binary.NativeEndian.AppendUint32(frame, size)
	frame = binary.NativeEndian.AppendUint32(frame, kind)
	frame = append(frame, payload...)
	_, err := w.Write(frame)
	return err
}

func readIPC(r io.Reader) (uint32, []byte, error) {
	header := make([]byte, ipcHeaderSize)
	if _, err := io.ReadFull(r, header); err != nil {
		return 0, nil, err
	}
	if string(header[:len(ipcMagic)]) != ipcMagic {
		return 0, nil, errors.New("sway IPC reply has no i3-ipc magic")
	}
	size := binary.NativeEndian.Uint32(header[len(ipcMagic):])
	kind := binary.NativeEndian.Uint32(header[len(ipcMagic)+4:])
	if size > ipcMaxPayload {
		return 0, nil, fmt.Errorf("sway IPC reply of %d bytes exceeds %d", size, ipcMaxPayload)
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return kind, payload, nil
}

// request sends one message and returns its reply payload, bounded by ctx.
func (c *ipc) request(ctx context.Context, kind uint32, payload string) ([]byte, error) {
	socket, err := c.connection()
	if err != nil {
		return nil, err
	}
	reply, err := exchange(ctx, socket, kind, payload)
	if err != nil {
		return nil, errors.Join(err, c.drop(socket))
	}
	return reply, nil
}

func exchange(ctx context.Context, socket net.Conn, kind uint32, payload string) ([]byte, error) {
	if err := wlwire.ArmDeadline(ctx, socket); err != nil {
		return nil, err
	}
	if err := writeIPC(socket, kind, []byte(payload)); err != nil {
		return nil, fmt.Errorf("sway IPC write: %w", err)
	}
	for {
		got, reply, err := readIPC(socket)
		if err != nil {
			return nil, fmt.Errorf("sway IPC read: %w", err)
		}
		if got == kind {
			return reply, nil
		}
	}
}

// command runs sway commands and fails with the first error sway reports.
func (c *ipc) command(ctx context.Context, commands ...string) error {
	reply, err := c.request(ctx, ipcRunCommand, strings.Join(commands, "; "))
	if err != nil {
		return err
	}
	return commandResult(reply)
}

func commandResult(reply []byte) error {
	var results []struct {
		// Success reports whether sway ran the command.
		Success bool `json:"success"`
		// Error is sway's reason for a failed command.
		Error string `json:"error"`
	}
	if err := json.Unmarshal(reply, &results); err != nil {
		return fmt.Errorf("sway command reply: %w", err)
	}
	for _, r := range results {
		if !r.Success {
			return fmt.Errorf("sway command failed: %s", r.Error)
		}
	}
	return nil
}

// rect is a rectangle in layout coordinates.
type rect struct {
	// X is the left edge.
	X int `json:"x"`
	// Y is the top edge.
	Y int `json:"y"`
	// Width is the horizontal size.
	Width int `json:"width"`
	// Height is the vertical size.
	Height int `json:"height"`
}

// node is a container of sway's layout tree.
type node struct {
	// ID identifies the container for the lifetime of the session.
	ID int64 `json:"id"`
	// Type is root, output, workspace, con or floating_con.
	Type string `json:"type"`
	// Name is the output name or the window title.
	Name string `json:"name"`
	// AppID is the Wayland application id.
	AppID string `json:"app_id"`
	// PID is the client process, 0 for a container without a window.
	PID int `json:"pid"`
	// Focused reports the container that has the seat's focus.
	Focused bool `json:"focused"`
	// Visible reports whether the window is shown on its output.
	Visible bool `json:"visible"`
	// Rect is the container in layout coordinates.
	Rect rect `json:"rect"`
	// WindowRect is the client area relative to Rect.
	WindowRect rect `json:"window_rect"`
	// Nodes are the tiled children.
	Nodes []node `json:"nodes"`
	// Floating are the floating children.
	Floating []node `json:"floating_nodes"`
}

// client is the window's client area in layout coordinates.
func (n node) client() rect {
	return rect{X: n.Rect.X + n.WindowRect.X, Y: n.Rect.Y + n.WindowRect.Y, Width: n.WindowRect.Width, Height: n.WindowRect.Height}
}

// view reports whether the node holds an application surface.
func (n node) view() bool {
	return (n.Type == "con" || n.Type == "floating_con") && n.PID > 0
}

// views returns the application windows below n, depth first, tiled
// before floating.
func (n node) views() []node {
	var out []node
	var walk func(node)
	walk = func(n node) {
		if n.view() {
			out = append(out, n)
		}
		for _, child := range n.Nodes {
			walk(child)
		}
		for _, child := range n.Floating {
			walk(child)
		}
	}
	walk(n)
	return out
}

func (c *ipc) tree(ctx context.Context) (node, error) {
	reply, err := c.request(ctx, ipcGetTree, "")
	if err != nil {
		return node{}, err
	}
	if c.treeReply != nil && bytes.Equal(reply, c.treeReply) {
		return c.treeRoot, nil
	}
	var root node
	if err := json.Unmarshal(reply, &root); err != nil {
		return node{}, fmt.Errorf("sway tree reply: %w", err)
	}
	if len(reply) <= maxCachedTreeBytes {
		c.treeReply, c.treeRoot = reply, root
	}
	return root, nil
}

// subscribe asks for window events on its own connection within ctx. The
// returned listen signals events until the connection ends and returns why
// it ended; closing the returned ipc ends it.
func subscribe(ctx context.Context, path string, events chan<- struct{}) (*ipc, func() error, error) {
	c, err := dialIPC(path)
	if err != nil {
		return nil, nil, err
	}
	socket := c.socket
	reply, err := exchange(ctx, socket, ipcSubscribe, `["window"]`)
	if err == nil {
		var result struct {
			// Success reports whether sway accepted the subscription.
			Success bool `json:"success"`
		}
		if err = json.Unmarshal(reply, &result); err == nil && !result.Success {
			err = errors.New("sway refused the window event subscription")
		}
	}
	if err == nil {
		// Events arrive for as long as the session runs.
		err = socket.SetDeadline(time.Time{})
	}
	if err != nil {
		return nil, nil, errors.Join(err, c.close())
	}
	listen := func() error {
		for {
			kind, _, err := readIPC(socket)
			if err != nil {
				return fmt.Errorf("sway window events: %w", err)
			}
			if kind == ipcEventWindow {
				select {
				case events <- struct{}{}:
				default:
				}
			}
		}
	}
	return c, listen, nil
}
