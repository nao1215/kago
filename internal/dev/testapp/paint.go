package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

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
