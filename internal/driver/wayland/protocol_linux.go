//go:build linux

package wayland

import (
	"context"
	"errors"
	"fmt"
	"image"
	"time"

	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/wlwire"
)

// Linux input event codes the virtual pointer sends.
const (
	btnLeft   = 0x110
	btnRight  = 0x111
	btnMiddle = 0x112

	stateReleased = 0
	statePressed  = 1

	axisVertical    = 0
	axisSourceWheel = 0
	// wheelStep is the scroll distance of one notch, as libinput reports it.
	wheelStep = 15

	keymapFormatXKB = 1

	// maxStride bounds a capture buffer's row: four bytes per pixel of the
	// widest output, with room for alignment.
	maxStride = 4*gui.MaxSide + 64
)

// inputDevices holds the virtual pointer and keyboard of one session.
type inputDevices struct {
	w        *wlwire.Client
	pointer  uint32
	keyboard uint32
	keys     keymap
	start    time.Time
	// skew moves event times ahead of the clock, so events can be spaced
	// in event time without waiting.
	skew time.Duration
	// modifiers is the mask of the modifier keys held down.
	modifiers uint32
	// at is where the last motion put the pointer on the output;
	// moved is false before the first.
	at    image.Point
	moved bool
}

// capturer holds the globals a screencopy of the output needs.
type capturer struct {
	w          *wlwire.Client
	output     uint32
	shm        uint32
	screencopy uint32
	// frames keeps the buffer of the last frame for the next frame of the
	// same shape; when nil, copyFrame creates and destroys one each frame.
	frames *frameCache
}

// frameCache is the buffer copyFrame kept and the shape it was made for.
type frameCache struct {
	buffer *wlwire.ShmBuffer
	shape  [4]uint32
}

// openCapture binds the globals a screencopy needs.
func openCapture(w *wlwire.Client) (*capturer, error) {
	c := &capturer{w: w}
	binds := []struct {
		iface   string
		version uint32
		id      *uint32
	}{
		{"wl_output", 1, &c.output},
		{"wl_shm", 1, &c.shm},
		{"zwlr_screencopy_manager_v1", 3, &c.screencopy},
	}
	for _, b := range binds {
		id, err := w.Bind(b.iface, b.version)
		if err != nil {
			return nil, err
		}
		*b.id = id
	}
	return c, nil
}

// openDevices creates the virtual pointer and keyboard on the compositor's
// seat and waits until the compositor handled the requests sent on w.
func openDevices(ctx context.Context, w *wlwire.Client) (*inputDevices, error) {
	d := &inputDevices{w: w, start: time.Now()}
	seat, err := w.Bind("wl_seat", 1)
	if err != nil {
		return nil, err
	}
	pointers, err := w.Bind("zwlr_virtual_pointer_manager_v1", 1)
	if err != nil {
		return nil, err
	}
	keyboards, err := w.Bind("zwp_virtual_keyboard_manager_v1", 1)
	if err != nil {
		return nil, err
	}
	d.pointer = w.C.NewID()
	if err := w.C.Send(pointers, pointerManagerCreate, (&wlwire.Args{}).Uint(seat).Uint(d.pointer)); err != nil {
		return nil, err
	}
	d.keyboard = w.C.NewID()
	if err := w.C.Send(keyboards, keyboardManagerCreate, (&wlwire.Args{}).Uint(seat).Uint(d.keyboard)); err != nil {
		return nil, err
	}
	if err := d.uploadKeymap(); err != nil {
		return nil, err
	}
	return d, w.Roundtrip(ctx)
}

// now is the event timestamp in milliseconds.
func (d *inputDevices) now() uint32 {
	// #nosec G115 -- Wayland event times are milliseconds that wrap at 32 bits by definition.
	return uint32((time.Since(d.start) + d.skew).Milliseconds())
}

// advance moves later event times ahead by gap.
func (d *inputDevices) advance(gap time.Duration) { d.skew += gap }

// uploadKeymap sends the current keymap to the virtual keyboard.
func (d *inputDevices) uploadKeymap() error {
	text := d.keys.text()
	file, err := wlwire.MemFile("kago-keymap", []byte(text+"\x00"))
	if err != nil {
		return err
	}
	// #nosec G115 -- The keymap is a few hundred bytes.
	size := uint32(len(text) + 1)
	err = d.w.C.Send(d.keyboard, vkKeymap, (&wlwire.Args{}).Uint(keymapFormatXKB).FD(int(file.Fd())).Uint(size))
	return errors.Join(err, file.Close())
}

// prepare binds every key of names that is outside the US layout before
// any of them is pressed, and sends the keymap once if that changed it. A
// chord then presses its modifiers on the keymap its key uses: a client that
// rebuilds its keyboard state on a new keymap, as Qt does, would read a key
// sent after the replacement without the modifiers pressed before it, since
// the compositor does not send them again.
func (d *inputDevices) prepare(ctx context.Context, names []string, fence func(context.Context) error) error {
	next, changed, err := d.keys.withChord(names, func() error { return fence(ctx) })
	if err != nil || !changed {
		return err
	}
	previous := d.keys
	d.keys = next
	if err := d.uploadKeymap(); err != nil {
		d.keys = previous
		return err
	}
	return nil
}

// key sends one key event for a key name or character, rebinding a spare
// key first when the character is outside the US layout. When every spare
// key is bound, fence waits until the application has read the input sent
// so far, and the spare keys are released.
func (d *inputDevices) key(ctx context.Context, name string, state uint32, fence func(context.Context) error) (key, error) {
	k, changed, err := d.keys.lookup(name)
	if errors.Is(err, errSparesTaken) {
		if err := fence(ctx); err != nil {
			return key{}, err
		}
		d.keys.release()
		k, changed, err = d.keys.lookup(name)
	}
	if err != nil {
		return key{}, err
	}
	if changed {
		if err := d.uploadKeymap(); err != nil {
			return key{}, err
		}
	}
	return k, d.sendKey(k.code, state)
}

// sendKey sends one key event, followed by the modifier state when the key
// is a modifier: the compositor takes a virtual keyboard's modifiers from
// that request, not from its key events.
func (d *inputDevices) sendKey(code, state uint32) error {
	if err := d.w.C.Send(d.keyboard, vkKey, (&wlwire.Args{}).Uint(d.now()).Uint(code).Uint(state)); err != nil {
		return err
	}
	mask, ok := modifierMasks[code]
	if !ok {
		return nil
	}
	if state == statePressed {
		d.modifiers |= mask
	} else {
		d.modifiers &^= mask
	}
	return d.w.C.Send(d.keyboard, vkModifiers, (&wlwire.Args{}).Uint(d.modifiers).Uint(0).Uint(0).Uint(0))
}

// moveTo puts the pointer at layout point (x, y) of a layout of the given extent.
func (d *inputDevices) moveTo(x, y, width, height int) error {
	if x < 0 || y < 0 || x >= width || y >= height {
		return fmt.Errorf("point %d,%d lies outside the %dx%d output", x, y, width, height)
	}
	// #nosec G115 -- The point was checked to lie in 0..width and 0..height, and driver.CheckSize bounds both.
	a := (&wlwire.Args{}).Uint(d.now()).Uint(uint32(x)).Uint(uint32(y)).Uint(uint32(width)).Uint(uint32(height))
	if err := d.w.C.Send(d.pointer, pointerMotionAbsolute, a); err != nil {
		return err
	}
	d.at, d.moved = image.Pt(x, y), true
	return d.frame()
}

func (d *inputDevices) button(code, state uint32) error {
	if err := d.w.C.Send(d.pointer, pointerButton, (&wlwire.Args{}).Uint(d.now()).Uint(code).Uint(state)); err != nil {
		return err
	}
	return d.frame()
}

// wheel scrolls notches on the vertical axis; positive is down. Each notch
// is a pointer frame of its own, as a mouse wheel sends it and as the X11
// and Windows drivers send one wheel event per notch: a client turns one
// frame into one scroll event, so notches sent in one frame would reach an
// application that steps once per event as a single notch.
func (d *inputDevices) wheel(notches int) error {
	step := int32(1)
	if notches < 0 {
		step, notches = -1, -notches
	}
	for range notches {
		if err := d.w.C.Send(d.pointer, pointerAxisSource, (&wlwire.Args{}).Uint(axisSourceWheel)); err != nil {
			return err
		}
		a := (&wlwire.Args{}).Uint(d.now()).Uint(axisVertical).Int(wlwire.FixedFrom(float64(step * wheelStep))).Int(step)
		if err := d.w.C.Send(d.pointer, pointerAxisDiscrete, a); err != nil {
			return err
		}
		if err := d.frame(); err != nil {
			return err
		}
	}
	return nil
}

func (d *inputDevices) frame() error { return d.w.C.Send(d.pointer, pointerFrame, nil) }

// frameShape collects the events of one screencopy frame.
type frameShape struct {
	format, width, height, stride, flags uint32
	offered, done, ready, failed         bool
}

func (f *frameShape) on(msg wlwire.Message) error {
	rd := wlwire.Reader{B: msg.Body}
	switch msg.Opcode {
	case frameEventBuffer:
		format, width, height, stride := rd.Uint(), rd.Uint(), rd.Uint(), rd.Uint()
		if rd.Err == nil && (format == wlwire.ShmFormatXRGB8888 || format == wlwire.ShmFormatARGB8888) && !f.offered {
			f.format, f.width, f.height, f.stride, f.offered = format, width, height, stride, true
		}
	case frameEventBufferDone:
		f.done = true
	case frameEventFlags:
		f.flags = rd.Uint()
	case frameEventReady:
		f.ready = true
	case frameEventFailed:
		f.failed = true
	}
	return rd.Err
}

// capture copies the layout region r of the output into an RGBA image.
func (c *capturer) capture(ctx context.Context, r rect) (*image.RGBA, error) {
	var img *image.RGBA
	request := func(frame uint32) *wlwire.Args {
		// #nosec G115 -- r lies within the output, which driver.CheckSize bounds.
		x, y, w, h := int32(r.X), int32(r.Y), int32(r.Width), int32(r.Height)
		return (&wlwire.Args{}).Uint(frame).Int(0).Uint(c.output).Int(x).Int(y).Int(w).Int(h)
	}
	err := c.copyFrame(ctx, screencopyCaptureRegion, request, frameCopy, func(f *frameShape, pixels []byte) {
		img = toRGBA(pixels, int(f.width), int(f.height), int(f.stride), f.flags&frameFlagYInvert != 0)
	})
	return img, err
}

// copyFrame asks the compositor for a frame with the capture request,
// copies it into shared memory with the copy request and hands the pixels
// to done. A copy_with_damage request returns only once the output changed.
func (c *capturer) copyFrame(ctx context.Context, capture uint16, request func(uint32) *wlwire.Args, copyOp uint16, done func(*frameShape, []byte)) (err error) {
	frame := c.w.C.NewID()
	var f frameShape
	c.w.Handle(frame, f.on)
	defer func() {
		c.w.Forget(frame)
		err = errors.Join(err, c.w.C.Send(frame, frameDestroy, nil))
	}()
	if err := c.w.C.Send(c.screencopy, capture, request(frame)); err != nil {
		return err
	}
	for !f.done && !f.failed {
		if err := c.w.Dispatch(ctx); err != nil {
			return err
		}
	}
	if f.failed || !f.offered {
		return errors.New("the compositor offered no shared-memory buffer for the capture")
	}
	buffer, err := c.frameBuffer(&f)
	if err != nil {
		return err
	}
	if c.frames == nil {
		defer func() { err = errors.Join(err, buffer.Destroy()) }()
	}
	if err := c.w.C.Send(frame, copyOp, (&wlwire.Args{}).Uint(buffer.ID)); err != nil {
		return err
	}
	for !f.ready && !f.failed {
		if err := c.w.Dispatch(ctx); err != nil {
			return err
		}
	}
	if f.failed {
		return errors.New("the compositor failed to copy the frame")
	}
	done(&f, buffer.Pixels)
	return nil
}

// frameBuffer returns a buffer of the frame's shape: a new one when c
// caches no frames, the cache's otherwise.
func (c *capturer) frameBuffer(f *frameShape) (*wlwire.ShmBuffer, error) {
	create := func() (*wlwire.ShmBuffer, error) { return c.shmBuffer(f.width, f.height, f.stride, f.format) }
	if c.frames == nil {
		return create()
	}
	return c.frames.get([4]uint32{f.width, f.height, f.stride, f.format}, create)
}

// get returns the kept buffer when it has shape, and otherwise a new one
// from create, which replaces it.
func (fc *frameCache) get(shape [4]uint32, create func() (*wlwire.ShmBuffer, error)) (*wlwire.ShmBuffer, error) {
	if fc.buffer != nil && fc.shape == shape {
		return fc.buffer, nil
	}
	buffer, err := create()
	if err != nil {
		return buffer, err
	}
	if fc.buffer != nil {
		if err := fc.buffer.Destroy(); err != nil {
			return nil, errors.Join(err, buffer.Destroy())
		}
	}
	fc.buffer, fc.shape = buffer, shape
	return buffer, nil
}

// shmBuffer creates a shared-memory buffer of the shape the compositor
// offered, after checking that the shape fits the output limits.
func (c *capturer) shmBuffer(width, height, stride, format uint32) (*wlwire.ShmBuffer, error) {
	if width == 0 || height == 0 || stride < 4*width || stride > maxStride || height > gui.MaxSide {
		return nil, fmt.Errorf("the compositor offered a %dx%d buffer with stride %d", width, height, stride)
	}
	// #nosec G115 -- The checks above bound stride and height, and width by stride, so each fits int32.
	return wlwire.NewShmBuffer(c.w.C, c.shm, int32(width), int32(height), int32(stride), format)
}

// toRGBA converts little-endian XRGB8888 or ARGB8888 rows into an owned
// opaque RGBA image, flipping rows when the compositor wrote them bottom up.
func toRGBA(pixels []byte, width, height, stride int, flipped bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		src := y
		if flipped {
			src = height - 1 - y
		}
		row := pixels[src*stride : src*stride+width*4]
		out := img.Pix[y*img.Stride : y*img.Stride+width*4]
		for x := 0; x < width*4; x += 4 {
			out[x], out[x+1], out[x+2], out[x+3] = row[x+2], row[x+1], row[x], 0xff
		}
	}
	return img
}
