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
	"github.com/jezek/xgb/shape"
	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/process"
)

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
	events := uint32(xproto.EventMaskExposure | xproto.EventMaskKeyPress | xproto.EventMaskButtonPress | xproto.EventMaskButtonRelease | xproto.EventMaskPointerMotion | xproto.EventMaskEnterWindow | xproto.EventMaskStructureNotify | xproto.EventMaskFocusChange)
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
	if err := setClass(a.c, window); err != nil {
		return err
	}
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
	if os.Getenv("KAGO_SHAPED_POPUP") == "1" {
		// Keep only the left half, as a popup with a nonrectangular SHAPE
		// bounding region leaves the rest to the windows below it.
		if err := shape.Init(a.c); err != nil {
			return err
		}
		if err := shape.RectanglesChecked(a.c, shape.SoSet, shape.SkBounding, xproto.ClipOrderingUnsorted, window, 0, 0, []xproto.Rectangle{{Width: 40, Height: 60}}).Check(); err != nil {
			return err
		}
	}
	a.popup = window
	return xproto.MapWindowChecked(a.c, window).Check()
}

// x11Class is the WM_CLASS of every top-level: instance and class, each
// ending in a zero byte. Toolkits set one on every top-level, and labwc before
// 0.8 (0.7.1 in Ubuntu 24.04) applies its window rules, kago's "no server
// decoration" among them, only to a window that has one: without it a window
// mapped at the output size kept a title bar and shrank to 318x215 at 320x240.
const x11Class = "kago-testapp\x00Kago-testapp\x00"

// setClass sets WM_CLASS on window.
func setClass(c *xgb.Conn, window xproto.Window) error {
	// #nosec G115 -- The class is a short constant.
	return xproto.ChangePropertyChecked(c, xproto.PropModeReplace, window, xproto.AtomWmClass, xproto.AtomString, 8, uint32(len(x11Class)), []byte(x11Class)).Check()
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
	if err := setClass(a.c, wrapper); err != nil {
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
func (a *application) drawSecondary() (err error) {
	gc, err := xproto.NewGcontextId(a.c)
	if err != nil {
		return err
	}
	if err := xproto.CreateGCChecked(a.c, gc, xproto.Drawable(a.secondary), xproto.GcForeground, []uint32{0xffffff}).Check(); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, xproto.FreeGCChecked(a.c, gc).Check()) }()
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

// startHelper starts a second process of the test application that opens a
// dialog transient for the main window.
func (a *application) startHelper() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	env := append(os.Environ(), fmt.Sprintf("KAGO_HELPER_FOR=%d", a.window))
	_, err = process.Start(context.Background(), executable, nil, env, "", io.Discard)
	return err
}

// helper runs the process startHelper starts. It maps a marked green dialog,
// transient for the window owner names, that answers _NET_WM_PING. A key
// press keeps it busy for 1.2 seconds before it repaints the dialog blue and
// reads its next event, like a helper process that handles input slowly
// while the main application stays responsive.
func helper(c *xgb.Conn, owner string) error {
	a, gc, err := openHelper(c, owner)
	if err != nil {
		return err
	}
	for {
		event, err := c.WaitForEvent()
		if err != nil || event == nil {
			return err
		}
		if err := a.helperEvent(gc, event); err != nil {
			if errors.Is(err, errClosed) {
				return nil
			}
			return err
		}
	}
}

// openHelper maps the helper's dialog and returns it as the application's
// window with the graphics context that draws its marker.
func openHelper(c *xgb.Conn, owner string) (*application, xproto.Gcontext, error) {
	id, err := strconv.ParseUint(owner, 10, 32)
	if err != nil {
		return nil, 0, err
	}
	screen := xproto.Setup(c).DefaultScreen(c)
	window, err := xproto.NewWindowId(c)
	if err != nil {
		return nil, 0, err
	}
	if err := xproto.CreateWindowChecked(c, screen.RootDepth, window, screen.Root, 60, 60, 160, 120, 0, xproto.WindowClassInputOutput, screen.RootVisual, xproto.CwBackPixel|xproto.CwEventMask, []uint32{0x27ae60, xproto.EventMaskKeyPress | xproto.EventMaskExposure}).Check(); err != nil {
		return nil, 0, err
	}
	gc, err := xproto.NewGcontextId(c)
	if err != nil {
		return nil, 0, err
	}
	if err := xproto.CreateGCChecked(c, gc, xproto.Drawable(window), xproto.GcForeground, []uint32{0xffffff}).Check(); err != nil {
		return nil, 0, err
	}
	a := &application{c: c, window: window}
	if err := a.supportPing(window); err != nil {
		return nil, 0, err
	}
	name := "kago helper"
	// #nosec G115 -- The title is a short constant.
	if err := xproto.ChangePropertyChecked(c, xproto.PropModeReplace, window, xproto.AtomWmName, xproto.AtomString, 8, uint32(len(name)), []byte(name)).Check(); err != nil {
		return nil, 0, err
	}
	data := make([]byte, 4)
	xgb.Put32(data, uint32(id))
	if err := xproto.ChangePropertyChecked(c, xproto.PropModeReplace, window, xproto.AtomWmTransientFor, xproto.AtomWindow, 32, 1, data).Check(); err != nil {
		return nil, 0, err
	}
	return a, gc, xproto.MapWindowChecked(c, window).Check()
}

// helperEvent handles one event of the helper's dialog.
func (a *application) helperEvent(gc xproto.Gcontext, event xgb.Event) error {
	switch e := event.(type) {
	case xproto.ExposeEvent:
		// A marker keeps the dialog's frames from being one colour.
		return xproto.PolyFillRectangleChecked(a.c, xproto.Drawable(a.window), gc, []xproto.Rectangle{{X: 10, Y: 10, Width: 40, Height: 10}}).Check()
	case xproto.KeyPressEvent:
		<-time.After(1200 * time.Millisecond)
		if err := xproto.ChangeWindowAttributesChecked(a.c, a.window, xproto.CwBackPixel, []uint32{0x2980b9}).Check(); err != nil {
			return err
		}
		return xproto.ClearAreaChecked(a.c, true, a.window, 0, 0, 0, 0).Check()
	case xproto.ClientMessageEvent:
		return a.answerPing(e)
	}
	return nil
}
