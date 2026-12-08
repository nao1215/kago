//go:build linux

package wayland

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Interface names, request opcodes and event opcodes of the requests and
// events kago uses. Opcodes are the zero-based position of a request or an
// event within its interface.
const (
	// wl_display
	displaySync        = 0
	displayGetRegistry = 1
	displayEventError  = 0
	displayEventDelete = 1

	// wl_registry
	registryBind        = 0
	registryEventGlobal = 0
	registryEventRemove = 1

	// wl_callback
	callbackEventDone = 0

	// wl_shm, wl_shm_pool, wl_buffer
	shmCreatePool     = 0
	poolCreateBuffer  = 0
	poolDestroy       = 1
	bufferDestroy     = 0
	shmFormatXRGB8888 = 1
	shmFormatARGB8888 = 0

	// wl_seat, wl_keyboard
	seatGetKeyboard     = 1
	keyboardEventKeymap = 0
	keyboardRelease     = 0

	// zwlr_screencopy_manager_v1, zwlr_screencopy_frame_v1
	screencopyCaptureOutput = 0
	screencopyCaptureRegion = 1
	frameCopy               = 0
	frameDestroy            = 1
	frameCopyWithDamage     = 2
	frameEventBuffer        = 0
	frameEventFlags         = 1
	frameEventReady         = 2
	frameEventFailed        = 3
	frameEventBufferDone    = 6
	frameFlagYInvert        = 1

	// zwlr_virtual_pointer_manager_v1, zwlr_virtual_pointer_v1
	pointerManagerCreate  = 0
	pointerMotionAbsolute = 1
	pointerButton         = 2
	pointerAxis           = 3
	pointerFrame          = 4
	pointerAxisSource     = 5
	pointerAxisDiscrete   = 7
	pointerDestroy        = 8

	// zwp_virtual_keyboard_manager_v1, zwp_virtual_keyboard_v1
	keyboardManagerCreate = 0
	vkKeymap              = 0
	vkKey                 = 1
	vkModifiers           = 2
	vkDestroy             = 3
)

// global is one object the compositor advertises.
type global struct {
	name    uint32
	version uint32
}

// handler receives the events of one object during a roundtrip.
type handler func(message) error

// client drives one connection synchronously: requests are sent, then
// roundtrip reads and dispatches events until the compositor has handled
// everything sent before it.
type client struct {
	c        *conn
	registry uint32
	globals  map[string]global
	handlers map[uint32]handler
}

func newClient(c *conn) *client {
	return &client{c: c, globals: map[string]global{}, handlers: map[uint32]handler{}}
}

// connect opens the display and collects the advertised globals.
func connect(ctx context.Context, runtimeDir, name string) (*client, error) {
	c, err := dial(runtimeDir, name)
	if err != nil {
		return nil, err
	}
	w := newClient(c)
	if err := w.start(ctx); err != nil {
		return nil, errors.Join(err, c.close())
	}
	return w, nil
}

func (w *client) start(ctx context.Context) error {
	w.registry = w.c.newID()
	w.handlers[w.registry] = w.onRegistry
	if err := w.c.send(displayID, displayGetRegistry, (&args{}).uint(w.registry)); err != nil {
		return err
	}
	return w.roundtrip(ctx)
}

func (w *client) onRegistry(msg message) error {
	r := reader{b: msg.body}
	switch msg.opcode {
	case registryEventGlobal:
		name := r.uint()
		iface := r.string()
		version := r.uint()
		if r.err == nil {
			w.globals[iface] = global{name: name, version: version}
		}
	case registryEventRemove:
		name := r.uint()
		for iface, g := range w.globals {
			if g.name == name {
				delete(w.globals, iface)
			}
		}
	}
	return r.err
}

// bind creates a client object for the advertised global iface, at the
// lower of version and the advertised version.
func (w *client) bind(iface string, version uint32) (uint32, error) {
	g, ok := w.globals[iface]
	if !ok {
		return 0, fmt.Errorf("the compositor does not offer %s", iface)
	}
	id := w.c.newID()
	a := (&args{}).uint(g.name).string(iface).uint(min(version, g.version)).uint(id)
	if err := w.c.send(w.registry, registryBind, a); err != nil {
		return 0, err
	}
	return id, nil
}

// roundtrip returns once the compositor has handled every request sent
// before it, dispatching the events that arrive meanwhile.
func (w *client) roundtrip(ctx context.Context) error {
	callback := w.c.newID()
	done := false
	w.handlers[callback] = func(msg message) error {
		done = msg.opcode == callbackEventDone
		return nil
	}
	defer delete(w.handlers, callback)
	if err := w.c.send(displayID, displaySync, (&args{}).uint(callback)); err != nil {
		return err
	}
	for !done {
		if err := w.dispatch(ctx); err != nil {
			return err
		}
	}
	return nil
}

// dispatch reads one event and hands it to its object's handler.
func (w *client) dispatch(ctx context.Context) error {
	if deadline, ok := ctx.Deadline(); ok {
		if err := w.c.socket.SetReadDeadline(deadline); err != nil {
			return err
		}
	} else if err := w.c.socket.SetReadDeadline(time.Time{}); err != nil {
		return err
	}
	msg, err := w.c.read()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%w: %w", ctx.Err(), err)
		}
		return err
	}
	if msg.sender == displayID {
		return w.onDisplay(msg)
	}
	if h, ok := w.handlers[msg.sender]; ok {
		return h(msg)
	}
	return nil
}

func (w *client) onDisplay(msg message) error {
	r := reader{b: msg.body}
	switch msg.opcode {
	case displayEventError:
		object := r.uint()
		code := r.uint()
		text := r.string()
		return fmt.Errorf("wayland protocol error on object %d (code %d): %s", object, code, text)
	case displayEventDelete:
		id := r.uint()
		if r.err == nil {
			delete(w.handlers, id)
			w.c.release(id)
		}
	}
	return r.err
}

func (w *client) close() error { return w.c.close() }
