// Command testapp draws deterministic X11 states for engine integration tests.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/process"
)

type application struct {
	depth                     byte
	frameTicks                int
	hidden                    bool
	popup                     xproto.Window
	secondary                 xproto.Window
	focusWidget               xproto.Window
	text                      string
	startupTicks              int
	minimumTicks              int
	wrapTicks                 int
	gdkQueue                  bool
	decoyOpened               bool
	secondaryTicks            int
	secondaryExposed          bool
	protocols, ping, delete   xproto.Atom
	quit                      string
	c                         *xgb.Conn
	window                    xproto.Window
	gc                        xproto.Gcontext
	width, height             uint16
	state                     uint32
	pressed                   bool
	ready                     string
	changes                   chan uint32
	animation                 int
	marker                    bool
	markerAnimation           bool
	buffer                    xproto.Pixmap
	bufferWidth, bufferHeight uint16
}

// errClosed ends the application cleanly after WM_DELETE_WINDOW.
var errClosed = errors.New("closed by WM_DELETE_WINDOW")

func main() {
	if err := run(); err != nil && !errors.Is(err, errClosed) {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	if os.Getenv("KAGO_LAUNCH_CHILD") == "1" {
		if err := os.Unsetenv("KAGO_LAUNCH_CHILD"); err != nil {
			return err
		}
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		_, err = process.Start(context.Background(), executable, nil, os.Environ(), "", io.Discard)
		return err
	}
	if code := os.Getenv("KAGO_EXIT"); code != "" {
		// Exit before mapping a window, like an application started with bad arguments.
		status, err := strconv.Atoi(code)
		if err != nil {
			return err
		}
		os.Exit(status)
	}
	c, err := xgb.NewConn()
	if err != nil {
		return err
	}
	defer c.Close()
	if os.Getenv("KAGO_BORDER") == "1" {
		return present(c)
	}
	a := application{markerAnimation: os.Getenv("KAGO_ANIMATE_MARKER") == "1", c: c, width: 320, height: 240, ready: os.Getenv("KAGO_READY"), quit: os.Getenv("KAGO_QUIT"), changes: make(chan uint32, 8)}
	switch os.Getenv("KAGO_MIN_SIZE") {
	case "1":
		a.width, a.height = 400, 300
	case "late":
		a.minimumTicks = 3
	}
	if value := os.Getenv("KAGO_INITIAL_STATE"); value != "" {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return err
		}
		a.state = uint32(n)
	}
	if os.Getenv("KAGO_ARGB") == "1" {
		a.frameTicks = 12
	}
	if os.Getenv("KAGO_SPLASH") == "1" {
		a.startupTicks = 15
	}
	if os.Getenv("KAGO_WRAP") == "1" {
		a.wrapTicks = 10
	}
	a.gdkQueue = os.Getenv("KAGO_GDK_QUEUE") == "1"
	if os.Getenv("KAGO_DECOY") == "1" {
		if err := a.openDecoy(); err != nil {
			return err
		}
	}
	if err := a.create(); err != nil {
		return err
	}
	events := make(chan []xgb.Event)
	dispatched := make(chan struct{})
	failures := make(chan error, 1)
	go a.read(events, dispatched, failures)
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-failures:
			return err
		case state := <-a.changes:
			if a.hidden {
				if err := xproto.MapWindowChecked(a.c, a.window).Check(); err != nil {
					return err
				}
				a.hidden = false
			}
			a.state = state
			if err := a.signal("idle"); err != nil {
				return err
			}
			if err := a.draw(); err != nil {
				return err
			}
		case <-ticker.C:
			// KAGO_QUIT names a file whose creation asks for a clean exit, as rosier's quit file does.
			if _, err := os.Stat(a.quit); a.quit != "" && err == nil {
				return nil
			}
			if err := a.tick(); err != nil {
				return err
			}
		case batch := <-events:
			for _, event := range batch {
				if err := a.event(event); err != nil {
					return err
				}
			}
			if a.gdkQueue {
				dispatched <- struct{}{}
			}
		}
	}
}

// read forwards X events to the main loop. With KAGO_GDK_QUEUE it reads like
// GDK: only once the main loop has dispatched the previous batch, it takes
// every queued event at once and answers _NET_WM_PING while reading, before
// the events read with the ping are dispatched.
func (a *application) read(events chan<- []xgb.Event, dispatched <-chan struct{}, failures chan<- error) {
	for {
		event, err := a.c.WaitForEvent()
		if err != nil {
			failures <- err
			return
		}
		if event == nil {
			return
		}
		if !a.gdkQueue {
			events <- []xgb.Event{event}
			continue
		}
		var batch []xgb.Event
		for event != nil {
			if message, ok := event.(xproto.ClientMessageEvent); ok {
				if err := a.answerPing(message); err != nil {
					failures <- err
					return
				}
			} else {
				batch = append(batch, event)
			}
			if event, err = a.c.PollForEvent(); err != nil {
				failures <- err
				return
			}
		}
		events <- batch
		<-dispatched
	}
}
func (a *application) create() error {
	screen := xproto.Setup(a.c).DefaultScreen(a.c)
	window, err := xproto.NewWindowId(a.c)
	if err != nil {
		return err
	}
	a.window = window
	visual, colormap, err := a.visual(screen)
	if err != nil {
		return err
	}
	mask := uint32(xproto.CwBackPixel | xproto.CwBorderPixel | xproto.CwEventMask | xproto.CwColormap)
	events := uint32(xproto.EventMaskExposure | xproto.EventMaskKeyPress | xproto.EventMaskButtonPress | xproto.EventMaskButtonRelease | xproto.EventMaskPointerMotion | xproto.EventMaskStructureNotify | xproto.EventMaskFocusChange)
	if err := xproto.CreateWindowChecked(a.c, a.depth, window, screen.Root, 0, 0, a.width, a.height, 0, xproto.WindowClassInputOutput, visual, mask, []uint32{0, 0, events, uint32(colormap)}).Check(); err != nil {
		return err
	}
	if err := a.identify(window); err != nil {
		return err
	}
	gc, err := xproto.NewGcontextId(a.c)
	if err != nil {
		return err
	}
	a.gc = gc
	font, err := xproto.NewFontId(a.c)
	if err != nil {
		return err
	}
	if err := xproto.OpenFontChecked(a.c, font, 5, "fixed").Check(); err != nil {
		return err
	}
	if err := xproto.CreateGCChecked(a.c, gc, xproto.Drawable(window), xproto.GcForeground|xproto.GcBackground|xproto.GcFont, []uint32{0xffffff, 0x183046, uint32(font)}).Check(); err != nil {
		return err
	}
	if err := xproto.MapWindowChecked(a.c, window).Check(); err != nil {
		return err
	}
	if os.Getenv("KAGO_CHILD_FOCUS") == "1" {
		focus, err := xproto.NewWindowId(a.c)
		if err != nil {
			return err
		}
		if err := xproto.CreateWindowChecked(a.c, 0, focus, window, 0, 0, 1, 1, 0, xproto.WindowClassInputOnly, 0, xproto.CwEventMask, []uint32{xproto.EventMaskKeyPress}).Check(); err != nil {
			return err
		}
		if err := xproto.MapWindowChecked(a.c, focus).Check(); err != nil {
			return err
		}
		a.focusWidget = focus
	}
	if a.frameTicks > 0 {
		return a.signal("busy")
	}
	return a.signal("idle")
}
func (a *application) signal(value string) error {
	if a.ready == "" {
		return nil
	}
	return os.WriteFile(a.ready, []byte(value), 0600)
}
func (a *application) draw() error {
	if a.frameTicks > 0 {
		return nil
	}
	if err := a.backBuffer(); err != nil {
		return err
	}
	if err := a.paint(xproto.Drawable(a.buffer)); err != nil {
		return err
	}
	// Only the completed frame reaches the window and its damage subscribers.
	if err := xproto.CopyAreaChecked(a.c, xproto.Drawable(a.buffer), xproto.Drawable(a.window), a.gc, 0, 0, 0, 0, a.width, a.height).Check(); err != nil {
		return err
	}

	return nil
}

// present behaves like xeyes: a window that keeps the default one-pixel X11
// border shows a window-sized pixmap with the Present extension, which
// XWayland flips, and paints again only on exposure. The window manager
// removes the border right after the window maps.
func present(c *xgb.Conn) error {
	ext, err := xproto.QueryExtension(c, 7, "Present").Reply()
	if err != nil {
		return err
	}
	if !ext.Present {
		return errors.New("the X server has no Present extension")
	}
	screen := xproto.Setup(c).DefaultScreen(c)
	a := application{c: c, depth: screen.RootDepth, width: 320, height: 240}
	if a.window, err = xproto.NewWindowId(c); err != nil {
		return err
	}
	// No background: like an Xt widget, the window shows only what was presented.
	if err := xproto.CreateWindowChecked(c, 0, a.window, screen.Root, 0, 0, a.width, a.height, 1, xproto.WindowClassInputOutput, 0, xproto.CwEventMask, []uint32{xproto.EventMaskExposure}).Check(); err != nil {
		return err
	}
	if err := a.identify(a.window); err != nil {
		return err
	}
	if a.gc, err = xproto.NewGcontextId(c); err != nil {
		return err
	}
	if err := xproto.CreateGCChecked(c, a.gc, xproto.Drawable(a.window), xproto.GcForeground, []uint32{0x183046}).Check(); err != nil {
		return err
	}
	if err := a.backBuffer(); err != nil {
		return err
	}
	if err := xproto.MapWindowChecked(c, a.window).Check(); err != nil {
		return err
	}
	for {
		event, err := c.WaitForEvent()
		if err != nil {
			return err
		}
		if event == nil {
			return nil
		}
		switch e := event.(type) {
		case xproto.ExposeEvent:
			if err := xproto.PolyFillRectangleChecked(c, xproto.Drawable(a.buffer), a.gc, []xproto.Rectangle{{Width: a.width, Height: a.height}}).Check(); err != nil {
				return err
			}
			if err := presentPixmap(c, ext.MajorOpcode, a.window, a.buffer); err != nil {
				return err
			}
		case xproto.ClientMessageEvent:
			if err := a.answerPing(e); err != nil {
				return err
			}
		}
	}
}

// presentPixmap sends PresentPixmap for the whole pixmap at the next frame;
// xgb has no Present binding. A window-sized pixmap lets XWayland flip it.
func presentPixmap(c *xgb.Conn, opcode byte, window xproto.Window, pixmap xproto.Pixmap) error {
	const length = 72
	buf := make([]byte, length)
	buf[0] = opcode
	buf[1] = 1 // PresentPixmap
	xgb.Put16(buf[2:], length/4)
	xgb.Put32(buf[4:], uint32(window))
	xgb.Put32(buf[8:], uint32(pixmap))
	// Serial, regions, offsets, CRTC, fences, options and MSC stay zero:
	// present everything as soon as possible.
	cookie := c.NewCookie(true, false)
	c.NewRequest(buf, cookie)
	return cookie.Check()
}
func (a *application) backBuffer() error {
	if a.buffer != 0 && a.bufferWidth == a.width && a.bufferHeight == a.height {
		return nil
	}
	if a.buffer != 0 {
		if err := xproto.FreePixmapChecked(a.c, a.buffer).Check(); err != nil {
			return err
		}
	}
	buffer, err := xproto.NewPixmapId(a.c)
	if err != nil {
		return err
	}
	depth := a.depth
	if err := xproto.CreatePixmapChecked(a.c, depth, buffer, xproto.Drawable(a.window), a.width, a.height).Check(); err != nil {
		return err
	}
	a.buffer = buffer
	a.bufferWidth = a.width
	a.bufferHeight = a.height
	return nil
}
func (a *application) paint(target xproto.Drawable) error {
	colors := []uint32{0x183046, 0xd35400, 0x2980b9, 0x27ae60, 0x8e44ad, 0xf1c40f, 0x16a085, 0x34495e, 0x111111, 0xeeeeee}
	// #nosec G115 -- The PID, fixed palette and short state label fit the X11 protocol fields.
	if err := xproto.ChangeGCChecked(a.c, a.gc, xproto.GcForeground, []uint32{colors[a.state%uint32(len(colors))] | 0xff000000}).Check(); err != nil {
		return err
	}
	if err := xproto.PolyFillRectangleChecked(a.c, target, a.gc, []xproto.Rectangle{{Width: a.width, Height: a.height}}).Check(); err != nil {
		return err
	}
	if err := xproto.ChangeGCChecked(a.c, a.gc, xproto.GcForeground, []uint32{0xffffffff}).Check(); err != nil {
		return err
	}
	if a.marker {
		// #nosec G115 -- The test window is fixed at 320 by 240 pixels.
		if err := xproto.PolyFillRectangleChecked(a.c, target, a.gc, []xproto.Rectangle{{X: int16(a.width) - 30, Y: int16(a.height) - 30, Width: 30, Height: 30}}).Check(); err != nil {
			return err
		}
	}
	if os.Getenv("KAGO_BLANK") == "1" {
		return nil
	}
	text := fmt.Sprintf("kago state %d", a.state)
	// #nosec G115 -- The PID, fixed palette and short state label fit the X11 protocol fields.
	return xproto.ImageText8Checked(a.c, byte(len(text)), target, a.gc, 20, 30, text).Check()
}
func (a *application) event(event xgb.Event) error {
	switch e := event.(type) {
	case xproto.ExposeEvent:
		if e.Window == a.secondary {
			if os.Getenv("KAGO_SECONDARY_LATE") == "1" {
				// The second client shows only its background colour first and
				// draws its content later, like a toolkit dialog building its widgets.
				a.secondaryTicks = 20
				return nil
			}
			if os.Getenv("KAGO_SECONDARY_UNPAINTED") == "1" && !a.secondaryExposed {
				// The second client ignores its first exposure and, without a
				// background, shows nothing until it is exposed again.
				a.secondaryExposed = true
				return nil
			}
			return a.drawSecondary()
		}
		if e.Window != a.window {
			return nil
		}
		if err := a.draw(); err != nil {
			return err
		}
		if os.Getenv("KAGO_DECOY_ABOVE") == "1" && !a.decoyOpened {
			// The decoy maps over the main client, so pointer input must raise main first.
			a.decoyOpened = true
			return a.openSecondary(false)
		}
		return nil
	case xproto.ConfigureNotifyEvent:
		if e.Window != a.window {
			return nil
		}
		a.width = e.Width
		a.height = e.Height
		return a.draw()
	case xproto.MappingNotifyEvent:
		return logEvent("mapping")
	case xproto.FocusOutEvent:
		if os.Getenv("KAGO_SLOW_BACKDROP") != "1" || e.Event != a.window || e.Mode != xproto.NotifyModeNormal || a.secondary == 0 {
			return nil
		}
		// Repaint the inactive state only after a busy moment, like a toolkit
		// that restyles every widget when its window loses focus.
		<-time.After(800 * time.Millisecond)
		a.state = 9
		return a.draw()
	case xproto.KeyPressEvent:
		if err := logEvent("key"); err != nil {
			return err
		}
		return a.key(e.Detail, e.Event)
	case xproto.ClientMessageEvent:
		return a.answerPing(e)
	case xproto.ButtonPressEvent:
		if err := logEvent(fmt.Sprintf("press@%d", e.Time)); err != nil {
			return err
		}
		if err := a.pointerReceipt("press", e.EventX, e.EventY); err != nil {
			return err
		}
		a.pressed = e.Detail == 1
		switch e.Detail {
		case 1:
			a.state = 2
		case 3:
			a.state = 3
		case 4:
			a.state = 4
		case 5:
			a.state = 5
		}
		return a.draw()
	case xproto.ButtonReleaseEvent:
		if err := a.pointerReceipt("release", e.EventX, e.EventY); err != nil {
			return err
		}
		a.pressed = false
	case xproto.MotionNotifyEvent:
		if a.pressed {
			a.state = 6
			return a.draw()
		}
	}
	return nil
}
func (a *application) key(code xproto.Keycode, target xproto.Window) error {
	if os.Getenv("KAGO_TRACE_INPUTS") == "1" {
		defer func() {
			_, _ = fmt.Fprintf(os.Stdout, "keycode=%d state=%d marker=%t animation=%t\n", code, a.state, a.marker, a.markerAnimation)
		}()
	}
	mapping, err := xproto.GetKeyboardMapping(a.c, code, 1).Reply()
	if err != nil {
		return err
	}
	if len(mapping.Keysyms) == 0 {
		return nil
	}
	sym := mapping.Keysyms[0]
	if sym&0xff000000 == 0x01000000 {
		sym &= 0x00ffffff
	}
	a.text += string(rune(sym))
	if path := os.Getenv("KAGO_TYPED"); path != "" {
		// #nosec G703 -- KAGO_TYPED explicitly selects this test process's receipt file.
		if err := os.WriteFile(path, []byte(a.text), 0600); err != nil {
			return err
		}
	}
	if target == a.secondary && sym != 0xff1b {
		if err := xproto.ChangeWindowAttributesChecked(a.c, target, xproto.CwBackPixel, []uint32{0x2980b9}).Check(); err != nil {
			return err
		}
		return xproto.ClearAreaChecked(a.c, true, target, 0, 0, 0, 0).Check()
	}
	switch mapping.Keysyms[0] {
	case 'd', 'g':
		if mapping.Keysyms[0] == 'g' {
			a.markerAnimation = true
		}
		if err := a.signal("busy"); err != nil {
			return err
		}
		time.AfterFunc(250*time.Millisecond, func() { a.changes <- 1 })
		return nil
	case 'a':
		a.animation = 12
		return a.signal("busy")
	case 0xffc5:
		if err := xproto.UnmapWindowChecked(a.c, a.window).Check(); err != nil {
			return err
		}
		a.hidden = true
		state := a.state
		time.AfterFunc(300*time.Millisecond, func() { a.changes <- state })
		return nil
	case 0xffc6:
		return xproto.ConfigureWindowChecked(a.c, a.window, xproto.ConfigWindowWidth|xproto.ConfigWindowHeight, []uint32{400, 300}).Check()
	case 0xffc4:
		return a.openSecondary(false)
	case 0xffc3:
		return a.openSecondary(true)
	case 0xff1b:
		if a.secondary != 0 {
			err := xproto.DestroyWindowChecked(a.c, a.secondary).Check()
			a.secondary = 0
			return err
		}
		a.state = 1
	case 'b':
		// Stay busy without reading events, like a toolkit loading a document
		// or compiling shaders; input sent meanwhile is read late.
		<-time.After(1200 * time.Millisecond)
		return nil
	case 'y':
		// Handle the key slowly, like a toolkit loading a module on first use.
		<-time.After(1200 * time.Millisecond)
		a.state = 1
	case 'p':
		return a.togglePopup()
	case 'q':
		// Exit mid-scenario, like a crash; the window vanishes without a replacement.
		os.Exit(0)
	case 'm':
		a.marker = !a.marker
	case 'r':
		a.state = 0
	default:
		a.state = 1
	}
	return a.draw()
}

func (a *application) tick() error {
	if a.secondaryTicks > 0 {
		a.secondaryTicks--
		if a.secondaryTicks == 0 && a.secondary != 0 {
			if err := a.drawSecondary(); err != nil {
				return err
			}
		}
	}
	if a.frameTicks > 0 {
		a.frameTicks--
		if a.frameTicks == 0 {
			if err := a.draw(); err != nil {
				return err
			}
			return a.signal("idle")
		}
	}
	if a.focusWidget != 0 {
		focus, err := xproto.GetInputFocus(a.c).Reply()
		if err != nil {
			return err
		}
		if focus.Focus == a.window {
			if err := xproto.SetInputFocusChecked(a.c, xproto.InputFocusPointerRoot, a.focusWidget, xproto.TimeCurrentTime).Check(); err != nil {
				return err
			}
		}
	}
	if a.minimumTicks > 0 {
		a.minimumTicks--
		if a.minimumTicks == 0 {
			return a.growToMinimum()
		}
	}
	if a.startupTicks > 0 {
		a.startupTicks--
		if a.startupTicks == 0 {
			return a.replaceWindow()
		}
	}
	if a.wrapTicks > 0 {
		a.wrapTicks--
		if a.wrapTicks == 0 {
			return a.wrap()
		}
	}
	if a.markerAnimation {
		a.marker = !a.marker
		if err := a.draw(); err != nil {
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
	return a.draw()
}

func init() { xgb.Logger.SetOutput(io.Discard) }

// minimumHints sets a 400x300 WM_NORMAL_HINTS minimum on window.
func (a *application) minimumHints(window xproto.Window) error {
	hints := make([]byte, 72)
	xgb.Put32(hints, 16)
	xgb.Put32(hints[20:], 400)
	xgb.Put32(hints[24:], 300)
	return xproto.ChangePropertyChecked(a.c, xproto.PropModeReplace, window, xproto.AtomWmNormalHints, xproto.AtomWmSizeHints, 32, 18, hints).Check()
}

// growToMinimum publishes the minimum after the window is mapped and drawn, then
// resizes to it, as GTK does once it has measured its widgets.
func (a *application) growToMinimum() error {
	if err := a.minimumHints(a.window); err != nil {
		return err
	}
	return xproto.ConfigureWindowChecked(a.c, a.window, xproto.ConfigWindowWidth|xproto.ConfigWindowHeight, []uint32{400, 300}).Check()
}

func (a *application) identify(window xproto.Window) error {
	if os.Getenv("KAGO_MIN_SIZE") == "1" {
		if err := a.minimumHints(window); err != nil {
			return err
		}
	}
	name := "kago secondary"
	if window == a.window {
		name = "kago main"
		if err := a.supportPing(window); err != nil {
			return err
		}
	}
	// #nosec G115 -- These test window titles contain fewer than 32 bytes.
	if err := xproto.ChangePropertyChecked(a.c, xproto.PropModeReplace, window, xproto.AtomWmName, xproto.AtomString, 8, uint32(len(name)), []byte(name)).Check(); err != nil {
		return err
	}
	if os.Getenv("KAGO_NO_FOCUS") == "1" {
		hints := make([]byte, 36)
		xgb.Put32(hints, 1)
		if err := xproto.ChangePropertyChecked(a.c, xproto.PropModeReplace, window, xproto.AtomWmHints, xproto.AtomWmHints, 32, 9, hints).Check(); err != nil {
			return err
		}
	}
	if os.Getenv("KAGO_NO_PID") == "1" {
		return nil
	}
	atom, err := xproto.InternAtom(a.c, false, 11, "_NET_WM_PID").Reply()
	if err != nil {
		return err
	}
	data := make([]byte, 4)
	// #nosec G115 -- The PID, fixed palette and short state label fit the X11 protocol fields.
	xgb.Put32(data, uint32(os.Getpid()))
	if err := xproto.ChangePropertyChecked(a.c, xproto.PropModeReplace, window, atom.Atom, xproto.AtomCardinal, 32, 1, data).Check(); err != nil {
		return err
	}

	return nil
}

// supportPing advertises _NET_WM_PING; kago pings before reusing a remapped keycode.
func (a *application) supportPing(window xproto.Window) error {
	protocols, err := xproto.InternAtom(a.c, false, 12, "WM_PROTOCOLS").Reply()
	if err != nil {
		return err
	}
	ping, err := xproto.InternAtom(a.c, false, 12, "_NET_WM_PING").Reply()
	if err != nil {
		return err
	}
	deleteWindow, err := xproto.InternAtom(a.c, false, 16, "WM_DELETE_WINDOW").Reply()
	if err != nil {
		return err
	}
	a.protocols, a.ping, a.delete = protocols.Atom, ping.Atom, deleteWindow.Atom
	// KAGO_DELETE=none leaves WM_DELETE_WINDOW out; KAGO_DELETE=ignore lists it but ignores the request.
	supported := []xproto.Atom{ping.Atom}
	if os.Getenv("KAGO_DELETE") != "none" {
		supported = append(supported, deleteWindow.Atom)
	}
	data := make([]byte, 4*len(supported))
	for i, atom := range supported {
		xgb.Put32(data[4*i:], uint32(atom))
	}
	// #nosec G115 -- At most two atoms.
	return xproto.ChangePropertyChecked(a.c, xproto.PropModeReplace, window, protocols.Atom, xproto.AtomAtom, 32, uint32(len(supported)), data).Check()
}

// answerPing returns a _NET_WM_PING to the root window after every earlier event was handled.
func (a *application) answerPing(e xproto.ClientMessageEvent) error {
	if e.Type == a.protocols && e.Format == 32 && xproto.Atom(e.Data.Data32[0]) == a.delete && os.Getenv("KAGO_DELETE") != "ignore" {
		return errClosed
	}
	if e.Type != a.protocols || e.Format != 32 || xproto.Atom(e.Data.Data32[0]) != a.ping {
		return nil
	}
	root := xproto.Setup(a.c).DefaultScreen(a.c).Root
	e.Window = root
	mask := uint32(xproto.EventMaskSubstructureNotify | xproto.EventMaskSubstructureRedirect)
	if os.Getenv("KAGO_QT_PONG") == "1" {
		// Qt 6 answers with StructureNotify instead of SubstructureNotify.
		mask = xproto.EventMaskStructureNotify | xproto.EventMaskSubstructureRedirect
	}
	return xproto.SendEventChecked(a.c, false, root, mask, string(e.Bytes())).Check()
}

func (a *application) togglePopup() error {
	if a.popup != 0 {
		err := xproto.DestroyWindowChecked(a.c, a.popup).Check()
		a.popup = 0
		return err
	}
	screen := xproto.Setup(a.c).DefaultScreen(a.c)
	window, err := xproto.NewWindowId(a.c)
	if err != nil {
		return err
	}
	mask := uint32(xproto.CwBackPixel | xproto.CwOverrideRedirect)
	if err := xproto.CreateWindowChecked(a.c, screen.RootDepth, window, screen.Root, 80, 80, 80, 60, 0, xproto.WindowClassInputOutput, screen.RootVisual, mask, []uint32{0x27ae60, 1}).Check(); err != nil {
		return err
	}
	if err := a.identify(window); err != nil {
		return err
	}
	a.popup = window
	return xproto.MapWindowChecked(a.c, window).Check()
}

// wrap moves the mapped main window into a new top-level wrapper and maps the
// wrapper, as Tk does with every toplevel: the window kago saw first as a
// top-level becomes a child of the client the window manager manages.
func (a *application) wrap() error {
	screen := xproto.Setup(a.c).DefaultScreen(a.c)
	wrapper, err := xproto.NewWindowId(a.c)
	if err != nil {
		return err
	}
	if err := xproto.CreateWindowChecked(a.c, screen.RootDepth, wrapper, screen.Root, 0, 0, a.width, a.height, 0, xproto.WindowClassInputOutput, screen.RootVisual, xproto.CwEventMask, []uint32{xproto.EventMaskKeyPress}).Check(); err != nil {
		return err
	}
	if err := a.supportPing(wrapper); err != nil {
		return err
	}
	name := "kago wrapper"
	// #nosec G115 -- The title is a short constant.
	if err := xproto.ChangePropertyChecked(a.c, xproto.PropModeReplace, wrapper, xproto.AtomWmName, xproto.AtomString, 8, uint32(len(name)), []byte(name)).Check(); err != nil {
		return err
	}
	if err := xproto.ReparentWindowChecked(a.c, a.window, wrapper, 0, 0).Check(); err != nil {
		return err
	}
	return xproto.MapWindowChecked(a.c, wrapper).Check()
}

func (a *application) replaceWindow() error {
	if err := xproto.DestroyWindowChecked(a.c, a.window).Check(); err != nil {
		return err
	}
	a.state = 7
	return a.create()
}

// openDecoy maps the secondary client before the main one exists. It waits for
// the decoy's first exposure: when both windows map within the same moment, labwc
// sometimes never maps the second one on the Wayland side, so it can never be
// activated or raised (observed with labwc 0.9.3 and Xwayland).
func (a *application) openDecoy() error {
	if err := a.openSecondary(false); err != nil {
		return err
	}
	for {
		event, err := a.c.WaitForEvent()
		if err != nil {
			return err
		}
		if expose, ok := event.(xproto.ExposeEvent); ok && expose.Window == a.secondary {
			return a.drawSecondary()
		}
	}
}

func (a *application) openSecondary(dialog bool) error {
	if a.secondary != 0 {
		return nil
	}
	screen := xproto.Setup(a.c).DefaultScreen(a.c)
	window, err := xproto.NewWindowId(a.c)
	if err != nil {
		return err
	}
	x, y, width, height := int16(60), int16(60), uint16(160), uint16(120)
	if os.Getenv("KAGO_SECONDARY_FULL") == "1" {
		// A top-level as large as the output, like a toolkit window after a splash.
		x, y, width, height = 0, 0, a.width, a.height
	}
	mask, values := uint32(xproto.CwBackPixel|xproto.CwEventMask), []uint32{0x27ae60, xproto.EventMaskKeyPress | xproto.EventMaskExposure}
	if os.Getenv("KAGO_SECONDARY_UNPAINTED") == "1" {
		mask, values = xproto.CwEventMask, values[1:]
	}
	if err := xproto.CreateWindowChecked(a.c, screen.RootDepth, window, screen.Root, x, y, width, height, 0, xproto.WindowClassInputOutput, screen.RootVisual, mask, values).Check(); err != nil {
		return err
	}
	if err := a.identify(window); err != nil {
		return err
	}
	if dialog {
		data := make([]byte, 4)
		xgb.Put32(data, uint32(a.window))
		if err := xproto.ChangePropertyChecked(a.c, xproto.PropModeReplace, window, xproto.AtomWmTransientFor, xproto.AtomWindow, 32, 1, data).Check(); err != nil {
			return err
		}
	}
	a.secondary = window
	if err := xproto.MapWindowChecked(a.c, window).Check(); err != nil {
		return err
	}
	return nil
}

// drawSecondary marks the secondary client's top-left corner so its frames are never one colour.
// It uses its own graphics context because the secondary client can differ in depth from the main one.
func (a *application) drawSecondary() error {
	gc, err := xproto.NewGcontextId(a.c)
	if err != nil {
		return err
	}
	if err := xproto.CreateGCChecked(a.c, gc, xproto.Drawable(a.secondary), xproto.GcForeground, []uint32{0xffffff}).Check(); err != nil {
		return err
	}
	defer func() { _ = xproto.FreeGCChecked(a.c, gc).Check() }()
	if os.Getenv("KAGO_SECONDARY_UNPAINTED") == "1" {
		// Without a background the client paints its own green.
		if err := xproto.ChangeGCChecked(a.c, gc, xproto.GcForeground, []uint32{0x27ae60}).Check(); err != nil {
			return err
		}
		if err := xproto.PolyFillRectangleChecked(a.c, xproto.Drawable(a.secondary), gc, []xproto.Rectangle{{Width: 400, Height: 300}}).Check(); err != nil {
			return err
		}
		if err := xproto.ChangeGCChecked(a.c, gc, xproto.GcForeground, []uint32{0xffffff}).Check(); err != nil {
			return err
		}
	}
	return xproto.PolyFillRectangleChecked(a.c, xproto.Drawable(a.secondary), gc, []xproto.Rectangle{{X: 10, Y: 10, Width: 40, Height: 10}}).Check()
}

func (a *application) visual(screen *xproto.ScreenInfo) (xproto.Visualid, xproto.Colormap, error) {
	a.depth = screen.RootDepth
	if os.Getenv("KAGO_ARGB") != "1" {
		return screen.RootVisual, screen.DefaultColormap, nil
	}
	for _, depth := range screen.AllowedDepths {
		if depth.Depth != 32 {
			continue
		}
		for _, visual := range depth.Visuals {
			if visual.Class != xproto.VisualClassTrueColor {
				continue
			}
			colormap, err := xproto.NewColormapId(a.c)
			if err != nil {
				return 0, 0, err
			}
			if err := xproto.CreateColormapChecked(a.c, xproto.ColormapAllocNone, colormap, screen.Root, visual.VisualId).Check(); err != nil {
				return 0, 0, err
			}
			a.depth = 32
			return visual.VisualId, colormap, nil
		}
	}
	return 0, 0, fmt.Errorf("ARGB test requires a depth-32 TrueColor visual")
}

func (a *application) pointerReceipt(kind string, x, y int16) error {
	path := os.Getenv("KAGO_POINTER_EVENTS")
	if path == "" {
		return nil
	}
	// #nosec G304 G703 -- This test process explicitly receives its receipt path from the caller.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(file, "%s %d %d\n", kind, x, y)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// logEvent appends kind to the KAGO_EVENT_LOG file, recording the order in
// which keymap changes, key presses and button presses (with their server
// time) reach the client.
func logEvent(kind string) error {
	path := os.Getenv("KAGO_EVENT_LOG")
	if path == "" {
		return nil
	}
	// #nosec G302 G304 G703 -- KAGO_EVENT_LOG explicitly selects this test process's log file.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, kind)
	return errors.Join(err, f.Close())
}
