//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/wlwire"
)

// wlApp is the Wayland test client. It reads the environment variables
// and files of the X11 client and paints the same colours by state; it
// has no font, so the state label is not drawn. Everything but reading the
// socket happens on the main loop.
type wlApp struct {
	w                              *wlwire.Client
	compositor, shm, wmBase, seat  uint32
	keyboard, pointer              uint32
	keys                           keymap
	modifiers                      uint32
	keyFocus, pointerFocus         uint32
	px, py                         float64
	pressed                        bool
	main, secondary                *toplevel
	helper                         bool
	hidden                         bool
	state                          uint32
	marker, markerAnimation, popup bool
	animation                      int
	startupTicks, minimumTicks     int
	text, ready, quit              string
	changes                        chan uint32
	ballast                        [][]byte
	idle                           *wlwire.Conn
	// scrolled is true between a scroll event and the pointer frame that
	// closes it.
	scrolled bool
	// batch (KAGO_BATCHED_POINTER) holds pointer events in held as
	// toolkits that handle input in batches do. With "read" the button
	// events of one socket read wait for its last event and act at the
	// pointer position after the read, as in iced. With "frame" every
	// pointer event waits for the 30 ms tick, and a release that shares its
	// tick with motions ignores them, as egui ignores the moves of the
	// frame that ends a drag.
	batch string
	held  []heldPointer
}

// heldPointer is a pointer event a batching client handles later: a motion
// to x, y or a button event.
type heldPointer struct {
	motion     bool
	x, y       float64
	at, button uint32
	down       bool
}

// runWayland runs the client on the Wayland display of WAYLAND_DISPLAY.
func runWayland() error {
	conn, err := wlwire.Dial(os.Getenv("XDG_RUNTIME_DIR"), os.Getenv("WAYLAND_DISPLAY"))
	if err != nil {
		return err
	}
	conn.KeepFDs()
	a := &wlApp{w: wlwire.NewClient(conn), ready: os.Getenv("KAGO_READY"), quit: os.Getenv("KAGO_QUIT"), changes: make(chan uint32, 8), helper: os.Getenv("KAGO_HELPER_FOR") != "", batch: os.Getenv("KAGO_BATCHED_POINTER")}
	defer func() { err = errors.Join(err, a.close()) }()
	if err := a.bind(); err != nil {
		return err
	}
	if err := a.configure(); err != nil {
		return err
	}
	return a.loop()
}

func (a *wlApp) bind() error {
	if err := a.w.Start(context.Background()); err != nil {
		return err
	}
	for _, b := range []struct {
		iface   string
		version uint32
		id      *uint32
	}{{"wl_compositor", 4, &a.compositor}, {"wl_shm", 1, &a.shm}, {"xdg_wm_base", 1, &a.wmBase}, {"wl_seat", 5, &a.seat}} {
		id, err := a.w.Bind(b.iface, b.version)
		if err != nil {
			return err
		}
		*b.id = id
	}
	a.w.Handle(a.wmBase, func(msg wlwire.Message) error {
		r := wlwire.Reader{B: msg.Body}
		if serial := r.Uint(); msg.Opcode == wmBaseEventPing && r.Err == nil {
			return a.w.C.Send(a.wmBase, wmBasePong, (&wlwire.Args{}).Uint(serial))
		}
		return r.Err
	})
	a.w.Handle(a.seat, a.onSeat)
	return nil
}

// configure opens the main window, or the helper's dialog, as the
// environment asks.
func (a *wlApp) configure() error {
	if a.helper {
		var err error
		a.main, err = a.openToplevel("kago helper", 160, 120, nil, a.paintSecondary(0x27ae60))
		return err
	}
	if value := os.Getenv("KAGO_INITIAL_STATE"); value != "" {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return err
		}
		a.state = uint32(n)
	}
	a.markerAnimation = os.Getenv("KAGO_ANIMATE_MARKER") == "1"
	if os.Getenv("KAGO_SPLASH") == "1" {
		a.startupTicks = 15
	}
	if os.Getenv("KAGO_IDLE_CONNECTION") == "1" {
		if err := a.openIdle(); err != nil {
			return err
		}
	}
	width, height := int32(320), int32(240)
	if os.Getenv("KAGO_MIN_SIZE") == "1" {
		width, height = 400, 300
	}
	main, err := a.openToplevel("kago main", width, height, nil, a.paintMain)
	if err != nil {
		return err
	}
	a.main = main
	switch os.Getenv("KAGO_MIN_SIZE") {
	case "1":
		err = main.setMinSize(400, 300)
	case "late":
		a.minimumTicks = 3
	}
	if err != nil {
		return err
	}
	return a.signal("idle")
}

// openIdle opens a second connection that asks for the registry and never
// reads, like a helper thread's connection that holds unread events.
func (a *wlApp) openIdle() error {
	conn, err := wlwire.Dial(os.Getenv("XDG_RUNTIME_DIR"), os.Getenv("WAYLAND_DISPLAY"))
	if err != nil {
		return err
	}
	a.idle = conn
	return conn.Send(wlwire.DisplayID, 1, (&wlwire.Args{}).Uint(conn.NewID()))
}

func (a *wlApp) close() error {
	err := a.w.Close()
	if a.idle != nil {
		err = errors.Join(err, a.idle.Close())
	}
	return err
}

// received is one event and whether it is the last of its socket read.
type received struct {
	msg  wlwire.Message
	last bool
}

// loop handles events, delayed changes and the 30 ms tick. A reader
// goroutine reads one event at a time and waits for the loop to take it,
// so a busy loop leaves later input unread in the socket.
func (a *wlApp) loop() error {
	events := make(chan received)
	failures := make(chan error, 1)
	go func() {
		for {
			msg, err := a.w.C.Read()
			if err != nil {
				failures <- err
				return
			}
			events <- received{msg: msg, last: !a.w.C.Buffered()}
		}
	}()
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for {
		var err error
		select {
		case err = <-failures:
		case event := <-events:
			err = a.w.Deliver(event.msg)
			if err == nil && event.last && a.batch == "read" {
				err = a.handleHeld()
			}
		case state := <-a.changes:
			err = a.change(state)
		case <-ticker.C:
			// KAGO_QUIT names a file whose creation asks for a clean exit.
			if _, statErr := os.Stat(a.quit); a.quit != "" && statErr == nil {
				return nil
			}
			if a.batch == "frame" {
				err = a.handleFrame()
			}
			if err == nil {
				err = a.tick()
			}
		}
		if errors.Is(err, errClosed) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// change shows a hidden main window again and paints state, as the end of
// a delayed redraw.
func (a *wlApp) change(state uint32) error {
	if a.hidden {
		a.hidden = false
		if err := a.main.requestMap(); err != nil {
			return err
		}
	}
	a.state = state
	// Read before the write: kago can read the file before this thread
	// returns from writing it.
	idle := time.Now()
	if err := a.signal("idle"); err != nil {
		return err
	}
	if err := timeline("idle", idle); err != nil {
		return err
	}
	if err := a.main.draw(); err != nil {
		return err
	}
	return timeline("drawn", time.Now())
}

func (a *wlApp) tick() error {
	if a.minimumTicks > 0 {
		if a.minimumTicks--; a.minimumTicks == 0 {
			// The minimum arrives after the first frame, as GTK sets it.
			if err := a.main.setMinSize(400, 300); err != nil {
				return err
			}
			return a.main.resize(400, 300)
		}
	}
	if a.startupTicks > 0 {
		if a.startupTicks--; a.startupTicks == 0 {
			return a.replaceMain()
		}
	}
	if a.markerAnimation {
		a.marker = !a.marker
		if err := a.main.draw(); err != nil {
			return err
		}
	}
	if a.animation <= 0 {
		return nil
	}
	a.animation--
	a.state = uint32(a.animation%2) + 8
	if a.animation == 0 {
		a.state = 7
		if err := a.signal("idle"); err != nil {
			return err
		}
	}
	return a.main.draw()
}

// replaceMain destroys the main window and opens a new one in state 7, like
// an application whose splash window gives way to its main window.
func (a *wlApp) replaceMain() error {
	if err := a.main.destroy(); err != nil {
		return err
	}
	a.state = 7
	main, err := a.openToplevel("kago main", 320, 240, nil, a.paintMain)
	a.main = main
	return err
}

// closeRequested ends the client when its main window is asked to close,
// with the status KAGO_CLOSE_STATUS names, unless KAGO_DELETE=ignore; a
// second window asked to close is destroyed.
func (a *wlApp) closeRequested(t *toplevel) error {
	if t != a.main {
		return a.closeSecondary()
	}
	if os.Getenv("KAGO_DELETE") == "ignore" {
		return nil
	}
	if code := os.Getenv("KAGO_CLOSE_STATUS"); code != "" {
		status, err := strconv.Atoi(code)
		if err != nil {
			return err
		}
		os.Exit(status)
	}
	return errClosed
}

func (a *wlApp) signal(value string) error {
	if a.ready == "" {
		return nil
	}
	return os.WriteFile(a.ready, []byte(value), 0600)
}

// paintMain draws the main window as paintState does.
func (a *wlApp) paintMain(pixels []byte, width, height, stride int) {
	paintState(pixels, width, height, stride, a.state, a.popup, a.marker)
}

// paintSecondary draws a second window in bg as paintDialog does.
func (a *wlApp) paintSecondary(bg uint32) func([]byte, int, int, int) {
	return func(pixels []byte, width, height, stride int) {
		paintDialog(pixels, width, height, stride, bg)
	}
}

func (a *wlApp) openSecondary(dialog bool) error {
	if a.secondary != nil {
		return nil
	}
	var parent *toplevel
	if dialog {
		parent = a.main
	}
	secondary, err := a.openToplevel("kago secondary", 160, 120, parent, a.paintSecondary(0x27ae60))
	a.secondary = secondary
	return err
}

// closeSecondary destroys the second window and shows a hidden main window again.
func (a *wlApp) closeSecondary() error {
	err := a.secondary.destroy()
	a.secondary = nil
	if a.hidden {
		a.hidden = false
		err = errors.Join(err, a.main.requestMap())
	}
	return err
}

// startHelper starts a second process of the test client that opens a
// dialog of its own, which handles a key slowly.
func (a *wlApp) startHelper() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	env := append(os.Environ(), fmt.Sprintf("KAGO_HELPER_FOR=%d", os.Getpid()))
	_, err = process.Start(context.Background(), executable, nil, env, "", io.Discard)
	return err
}
