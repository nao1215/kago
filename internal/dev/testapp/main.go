// Command testapp draws deterministic X11 states for engine integration tests.
package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

type application struct {
	popup                     xproto.Window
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

func main() {
	if err := run(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	c, err := xgb.NewConn()
	if err != nil {
		return err
	}
	defer c.Close()
	a := application{markerAnimation: os.Getenv("KAGO_ANIMATE_MARKER") == "1", c: c, width: 320, height: 240, ready: os.Getenv("KAGO_READY"), changes: make(chan uint32, 8)}
	if value := os.Getenv("KAGO_INITIAL_STATE"); value != "" {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return err
		}
		a.state = uint32(n)
	}
	if err := a.create(); err != nil {
		return err
	}
	events := make(chan xgb.Event)
	failures := make(chan error, 1)
	go func() {
		for {
			event, err := c.WaitForEvent()
			if err != nil {
				failures <- err
				return
			}
			if event == nil {
				return
			}
			events <- event
		}
	}()
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-failures:
			return err
		case state := <-a.changes:
			a.state = state
			if err := a.signal("idle"); err != nil {
				return err
			}
			if err := a.draw(); err != nil {
				return err
			}
		case <-ticker.C:
			if err := a.tick(); err != nil {
				return err
			}
		case event := <-events:
			if err := a.event(event); err != nil {
				return err
			}
		}
	}
}
func (a *application) create() error {
	screen := xproto.Setup(a.c).DefaultScreen(a.c)
	window, err := xproto.NewWindowId(a.c)
	if err != nil {
		return err
	}
	a.window = window
	mask := uint32(xproto.CwBackPixel | xproto.CwEventMask)
	events := uint32(xproto.EventMaskExposure | xproto.EventMaskKeyPress | xproto.EventMaskButtonPress | xproto.EventMaskButtonRelease | xproto.EventMaskPointerMotion | xproto.EventMaskStructureNotify)
	if err := xproto.CreateWindowChecked(a.c, screen.RootDepth, window, screen.Root, 0, 0, a.width, a.height, 0, xproto.WindowClassInputOutput, screen.RootVisual, mask, []uint32{0x183046, events}).Check(); err != nil {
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
	return a.signal("idle")
}
func (a *application) signal(value string) error {
	if a.ready == "" {
		return nil
	}
	return os.WriteFile(a.ready, []byte(value), 0600)
}
func (a *application) draw() error {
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
	depth := xproto.Setup(a.c).DefaultScreen(a.c).RootDepth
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
	if err := xproto.ChangeGCChecked(a.c, a.gc, xproto.GcForeground, []uint32{colors[a.state%uint32(len(colors))]}).Check(); err != nil {
		return err
	}
	if err := xproto.PolyFillRectangleChecked(a.c, target, a.gc, []xproto.Rectangle{{Width: a.width, Height: a.height}}).Check(); err != nil {
		return err
	}
	if err := xproto.ChangeGCChecked(a.c, a.gc, xproto.GcForeground, []uint32{0xffffff}).Check(); err != nil {
		return err
	}
	if a.marker {
		// #nosec G115 -- The test window is fixed at 320 by 240 pixels.
		if err := xproto.PolyFillRectangleChecked(a.c, target, a.gc, []xproto.Rectangle{{X: int16(a.width) - 30, Y: int16(a.height) - 30, Width: 30, Height: 30}}).Check(); err != nil {
			return err
		}
	}
	text := fmt.Sprintf("kago state %d", a.state)
	// #nosec G115 -- The PID, fixed palette and short state label fit the X11 protocol fields.
	return xproto.ImageText8Checked(a.c, byte(len(text)), target, a.gc, 20, 30, text).Check()
}
func (a *application) event(event xgb.Event) error {
	switch e := event.(type) {
	case xproto.ExposeEvent:
		return a.draw()
	case xproto.ConfigureNotifyEvent:
		a.width = e.Width
		a.height = e.Height
		return a.draw()
	case xproto.KeyPressEvent:
		return a.key(e.Detail)
	case xproto.ButtonPressEvent:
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
		a.pressed = false
	case xproto.MotionNotifyEvent:
		if a.pressed {
			a.state = 6
			return a.draw()
		}
	}
	return nil
}
func (a *application) key(code xproto.Keycode) error {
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
	case 'p':
		return a.togglePopup()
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

func (a *application) identify(window xproto.Window) error {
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
