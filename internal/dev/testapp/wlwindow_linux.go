//go:build linux

package main

import (
	"errors"

	"github.com/nao1215/kago/internal/wlwire"
)

// Opcodes of the requests and events the Wayland test client uses: the
// zero-based position of each within its interface.
const (
	compositorCreateSurface = 0

	surfaceDestroy      = 0
	surfaceAttach       = 1
	surfaceCommit       = 6
	surfaceDamageBuffer = 9

	wmBaseGetXdgSurface = 2
	wmBasePong          = 3
	wmBaseEventPing     = 0

	xdgSurfaceDestroy        = 0
	xdgSurfaceGetToplevel    = 1
	xdgSurfaceAckConfigure   = 4
	xdgSurfaceEventConfigure = 0

	toplevelDestroy        = 0
	toplevelSetParent      = 1
	toplevelSetTitle       = 2
	toplevelSetAppID       = 3
	toplevelSetMinSize     = 8
	toplevelEventConfigure = 0
	toplevelEventClose     = 1

	bufferEventRelease = 0
)

// toplevel is one xdg_toplevel window of the test client with the content
// paint draws into it.
type toplevel struct {
	app                              *wlApp
	surface, xdgSurface, xdgToplevel uint32
	width, height                    int32
	minWidth, minHeight              int32
	pendingWidth, pendingHeight      int32
	title                            string
	parent                           *toplevel
	mapped                           bool
	paint                            func(pixels []byte, width, height, stride int)
}

// openToplevel creates a window and makes its initial commit; it maps
// once the compositor's first configure is acknowledged and drawn.
func (a *wlApp) openToplevel(title string, width, height int32, parent *toplevel, paint func([]byte, int, int, int)) (*toplevel, error) {
	t := &toplevel{app: a, width: width, height: height, title: title, parent: parent, paint: paint}
	c := a.w.C
	t.surface, t.xdgSurface, t.xdgToplevel = c.NewID(), c.NewID(), c.NewID()
	a.w.Handle(t.xdgSurface, t.onXdgSurface)
	a.w.Handle(t.xdgToplevel, t.onToplevel)
	err := errors.Join(
		c.Send(a.compositor, compositorCreateSurface, (&wlwire.Args{}).Uint(t.surface)),
		c.Send(a.wmBase, wmBaseGetXdgSurface, (&wlwire.Args{}).Uint(t.xdgSurface).Uint(t.surface)),
		c.Send(t.xdgSurface, xdgSurfaceGetToplevel, (&wlwire.Args{}).Uint(t.xdgToplevel)),
	)
	if err != nil {
		return nil, err
	}
	return t, t.requestMap()
}

// requestMap sets the window's title, application id, parent and minimum
// size and makes the commit without a buffer that asks the compositor for a
// configure. Unmapping discards all of them, so a hidden window sends them
// again before it maps.
func (t *toplevel) requestMap() error {
	c := t.app.w.C
	err := errors.Join(
		c.Send(t.xdgToplevel, toplevelSetTitle, (&wlwire.Args{}).String(t.title)),
		c.Send(t.xdgToplevel, toplevelSetAppID, (&wlwire.Args{}).String("kago-testapp")),
	)
	if t.parent != nil {
		err = errors.Join(err, c.Send(t.xdgToplevel, toplevelSetParent, (&wlwire.Args{}).Uint(t.parent.xdgToplevel)))
	}
	if t.minWidth > 0 {
		err = errors.Join(err, c.Send(t.xdgToplevel, toplevelSetMinSize, (&wlwire.Args{}).Int(t.minWidth).Int(t.minHeight)))
	}
	return errors.Join(err, c.Send(t.surface, surfaceCommit, nil))
}

// setMinSize asks the compositor not to size the window below width by height.
func (t *toplevel) setMinSize(width, height int32) error {
	t.minWidth, t.minHeight = width, height
	return t.app.w.C.Send(t.xdgToplevel, toplevelSetMinSize, (&wlwire.Args{}).Int(width).Int(height))
}

func (t *toplevel) setTitle(title string) error {
	t.title = title
	return t.app.w.C.Send(t.xdgToplevel, toplevelSetTitle, (&wlwire.Args{}).String(title))
}

func (t *toplevel) onToplevel(msg wlwire.Message) error {
	r := wlwire.Reader{B: msg.Body}
	switch msg.Opcode {
	case toplevelEventConfigure:
		t.pendingWidth, t.pendingHeight = r.Int(), r.Int()
	case toplevelEventClose:
		return t.app.closeRequested(t)
	}
	return r.Err
}

// onXdgSurface acknowledges a configure, takes the size it suggests, never
// below the minimum, and draws.
func (t *toplevel) onXdgSurface(msg wlwire.Message) error {
	if msg.Opcode != xdgSurfaceEventConfigure {
		return nil
	}
	r := wlwire.Reader{B: msg.Body}
	serial := r.Uint()
	if r.Err != nil {
		return r.Err
	}
	if err := t.app.w.C.Send(t.xdgSurface, xdgSurfaceAckConfigure, (&wlwire.Args{}).Uint(serial)); err != nil {
		return err
	}
	if t.pendingWidth > 0 && t.pendingHeight > 0 {
		t.width, t.height = max(t.pendingWidth, t.minWidth), max(t.pendingHeight, t.minHeight)
	}
	t.mapped = true
	return t.draw()
}

// resize draws the window at a size the client chooses.
func (t *toplevel) resize(width, height int32) error {
	t.width, t.height = width, height
	return t.draw()
}

// draw paints a new buffer and commits it. Rows are padded past the
// window's width, so a reader that ignores the stride shows a skew. The
// buffer is destroyed once the compositor releases it.
func (t *toplevel) draw() error {
	if !t.mapped {
		return nil
	}
	c := t.app.w.C
	stride := 4*t.width + 64
	buffer, err := wlwire.NewShmBuffer(c, t.app.shm, t.width, t.height, stride, wlwire.ShmFormatXRGB8888)
	if err != nil {
		return err
	}
	t.paint(buffer.Pixels, int(t.width), int(t.height), int(stride))
	t.app.w.Handle(buffer.ID, func(msg wlwire.Message) error {
		if msg.Opcode != bufferEventRelease {
			return nil
		}
		return buffer.Destroy()
	})
	return errors.Join(
		c.Send(t.surface, surfaceAttach, (&wlwire.Args{}).Uint(buffer.ID).Int(0).Int(0)),
		c.Send(t.surface, surfaceDamageBuffer, (&wlwire.Args{}).Int(0).Int(0).Int(t.width).Int(t.height)),
		c.Send(t.surface, surfaceCommit, nil),
	)
}

// hide unmaps the window by committing no buffer; requestMap maps it again.
func (t *toplevel) hide() error {
	t.mapped = false
	c := t.app.w.C
	return errors.Join(c.Send(t.surface, surfaceAttach, (&wlwire.Args{}).Uint(0).Int(0).Int(0)), c.Send(t.surface, surfaceCommit, nil))
}

// destroy removes the window and its surface.
func (t *toplevel) destroy() error {
	c := t.app.w.C
	t.app.w.Forget(t.xdgSurface)
	t.app.w.Forget(t.xdgToplevel)
	return errors.Join(c.Send(t.xdgToplevel, toplevelDestroy, nil), c.Send(t.xdgSurface, xdgSurfaceDestroy, nil), c.Send(t.surface, surfaceDestroy, nil))
}

// fill paints the rectangle of width by height pixels at (x, y), clipped to
// the buffer, in the 0xRRGGBB colour.
func fill(pixels []byte, width, height, stride, x, y, w, h int, rgb uint32) {
	for row := max(y, 0); row < min(y+h, height); row++ {
		for col := max(x, 0); col < min(x+w, width); col++ {
			i := row*stride + col*4
			// #nosec G115 -- Each byte takes one channel of the 0xRRGGBB colour.
			pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte(rgb), byte(rgb>>8), byte(rgb>>16), 0xff
		}
	}
}

// gridColor is the colour KAGO_GRID paints at (x, y): red counts columns,
// green counts rows and blue holds the high bits of both, so every pixel of
// a window up to 4096 pixels a side differs from every other.
func gridColor(x, y int) uint32 {
	// #nosec G115 -- Each part is masked to one byte.
	return uint32(x&0xff)<<16 | uint32(y&0xff)<<8 | uint32((x>>8)&0xf|(y>>8)&0xf<<4)
}
