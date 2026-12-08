//go:build linux

package wlwire

import (
	"context"
	"errors"
	"fmt"
	"net"
)

// Opcodes of the core interfaces: the zero-based position of a request or
// an event within its interface.
const (
	// DisplaySync is wl_display.sync, which a wl_callback answers once the
	// compositor handled every earlier request.
	DisplaySync        = 0
	displayGetRegistry = 1
	displayEventError  = 0
	displayEventDelete = 1

	registryBind        = 0
	registryEventGlobal = 0
	registryEventRemove = 1

	callbackEventDone = 0

	shmCreatePool    = 0
	poolCreateBuffer = 0
	poolDestroy      = 1
	bufferDestroy    = 0
)

// Pixel formats of wl_shm: 32 bits a pixel, stored little endian as B, G,
// R, then alpha or an unused byte.
const (
	// ShmFormatARGB8888 has an alpha channel.
	ShmFormatARGB8888 = 0
	// ShmFormatXRGB8888 is opaque.
	ShmFormatXRGB8888 = 1
)

// global is one object the compositor advertises.
type global struct {
	name    uint32
	version uint32
}

// Handler receives the events of one object.
type Handler func(Message) error

// Client drives one connection: it binds globals, dispatches each event to
// its object's handler and waits for the compositor with Roundtrip.
type Client struct {
	// C is the connection the client sends and reads on.
	C        *Conn
	registry uint32
	globals  map[string]global
	handlers map[uint32]Handler
}

// NewClient wraps a connection whose registry is not requested yet.
func NewClient(c *Conn) *Client {
	return &Client{C: c, globals: map[string]global{}, handlers: map[uint32]Handler{}}
}

// Connect opens the display and collects the advertised globals.
func Connect(ctx context.Context, runtimeDir, name string) (*Client, error) {
	c, err := Dial(runtimeDir, name)
	if err != nil {
		return nil, err
	}
	w := NewClient(c)
	if err := w.Start(ctx); err != nil {
		return nil, errors.Join(err, c.Close())
	}
	return w, nil
}

// Start requests the registry and returns once its globals arrived.
func (w *Client) Start(ctx context.Context) error {
	w.registry = w.C.NewID()
	w.handlers[w.registry] = w.onRegistry
	if err := w.C.Send(DisplayID, displayGetRegistry, (&Args{}).Uint(w.registry)); err != nil {
		return err
	}
	return w.Roundtrip(ctx)
}

func (w *Client) onRegistry(msg Message) error {
	r := Reader{B: msg.Body}
	switch msg.Opcode {
	case registryEventGlobal:
		name := r.Uint()
		iface := r.String()
		version := r.Uint()
		if r.Err == nil {
			w.globals[iface] = global{name: name, version: version}
		}
	case registryEventRemove:
		name := r.Uint()
		for iface, g := range w.globals {
			if g.name == name {
				delete(w.globals, iface)
			}
		}
	}
	return r.Err
}

// Bind creates a client object for the advertised global iface, at the
// lower of version and the advertised version.
func (w *Client) Bind(iface string, version uint32) (uint32, error) {
	g, ok := w.globals[iface]
	if !ok {
		return 0, fmt.Errorf("the compositor does not offer %s", iface)
	}
	id := w.C.NewID()
	a := (&Args{}).Uint(g.name).String(iface).Uint(min(version, g.version)).Uint(id)
	if err := w.C.Send(w.registry, registryBind, a); err != nil {
		return 0, err
	}
	return id, nil
}

// Handle routes the events of object id to h.
func (w *Client) Handle(id uint32, h Handler) { w.handlers[id] = h }

// Forget stops routing the events of object id.
func (w *Client) Forget(id uint32) { delete(w.handlers, id) }

// Roundtrip returns once the compositor has handled every request sent
// before it, dispatching the events that arrive meanwhile.
func (w *Client) Roundtrip(ctx context.Context) error {
	callback := w.C.NewID()
	done := false
	w.handlers[callback] = func(msg Message) error {
		done = msg.Opcode == callbackEventDone
		return nil
	}
	defer delete(w.handlers, callback)
	if err := w.C.Send(DisplayID, DisplaySync, (&Args{}).Uint(callback)); err != nil {
		return err
	}
	for !done {
		if err := w.Dispatch(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Dispatch reads one event within the deadline of ctx and hands it to its
// object's handler.
func (w *Client) Dispatch(ctx context.Context) error {
	if err := ArmDeadline(ctx, w.C.socket); err != nil {
		return err
	}
	msg, err := w.C.Read()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%w: %w", ctx.Err(), err)
		}
		return err
	}
	return w.Deliver(msg)
}

// Deliver hands one event, read by the caller, to its object's handler.
// wl_display's events are handled here: a protocol error fails, and a
// deleted id is released for reuse.
func (w *Client) Deliver(msg Message) error {
	if msg.Sender == DisplayID {
		return w.onDisplay(msg)
	}
	if h, ok := w.handlers[msg.Sender]; ok {
		return h(msg)
	}
	return nil
}

func (w *Client) onDisplay(msg Message) error {
	r := Reader{B: msg.Body}
	switch msg.Opcode {
	case displayEventError:
		object := r.Uint()
		code := r.Uint()
		text := r.String()
		return fmt.Errorf("wayland protocol error on object %d (code %d): %s", object, code, text)
	case displayEventDelete:
		id := r.Uint()
		if r.Err == nil {
			delete(w.handlers, id)
			w.C.Release(id)
		}
	}
	return r.Err
}

// Close closes the connection.
func (w *Client) Close() error { return w.C.Close() }

// ArmDeadline gives socket the deadline of ctx, none without one. It fails
// when ctx already ended, so a deadline the ending context set is never
// replaced by a later one.
func ArmDeadline(ctx context.Context, socket net.Conn) error {
	deadline, _ := ctx.Deadline()
	if err := socket.SetDeadline(deadline); err != nil {
		return err
	}
	return ctx.Err()
}
