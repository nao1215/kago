//go:build linux

package wayland

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"golang.org/x/sys/unix"
)

// Linux input event codes the virtual pointer sends.
const (
	btnLeft   = 0x110
	btnRight  = 0x111
	btnMiddle = 0x112

	stateReleased = 0
	statePressed  = 1

	axisVertical    = 0
	axisHorizontal  = 1
	axisSourceWheel = 0
	// wheelStep is the scroll distance of one notch, as libinput reports it.
	wheelStep = 15

	keymapFormatXKB = 1

	// maxStride bounds a capture buffer's row: four bytes per pixel of the
	// widest output, with room for alignment.
	maxStride = 4*driver.MaxSide + 64
)

// devices holds the protocol objects of one session.
type devices struct {
	w          *client
	output     uint32
	shm        uint32
	screencopy uint32
	pointer    uint32
	keyboard   uint32
	keys       keymap
	start      time.Time
	// skew moves event times ahead of the clock, so events can be spaced
	// in event time without waiting.
	skew time.Duration
}

// openCapture binds the globals a screencopy needs.
func openCapture(w *client) (*devices, error) {
	d := &devices{w: w, start: time.Now()}
	binds := []struct {
		iface   string
		version uint32
		id      *uint32
	}{
		{"wl_output", 1, &d.output},
		{"wl_shm", 1, &d.shm},
		{"zwlr_screencopy_manager_v1", 3, &d.screencopy},
	}
	for _, b := range binds {
		id, err := w.bind(b.iface, b.version)
		if err != nil {
			return nil, err
		}
		*b.id = id
	}
	return d, nil
}

// openDevices binds the globals kago needs and creates the virtual pointer
// and keyboard on the compositor's seat.
func openDevices(ctx context.Context, w *client) (*devices, error) {
	d, err := openCapture(w)
	if err != nil {
		return nil, err
	}
	seat, err := w.bind("wl_seat", 1)
	if err != nil {
		return nil, err
	}
	pointers, err := w.bind("zwlr_virtual_pointer_manager_v1", 1)
	if err != nil {
		return nil, err
	}
	keyboards, err := w.bind("zwp_virtual_keyboard_manager_v1", 1)
	if err != nil {
		return nil, err
	}
	d.pointer = w.c.newID()
	if err := w.c.send(pointers, pointerManagerCreate, (&args{}).uint(seat).uint(d.pointer)); err != nil {
		return nil, err
	}
	d.keyboard = w.c.newID()
	if err := w.c.send(keyboards, keyboardManagerCreate, (&args{}).uint(seat).uint(d.keyboard)); err != nil {
		return nil, err
	}
	if err := d.uploadKeymap(); err != nil {
		return nil, err
	}
	return d, w.roundtrip(ctx)
}

// now is the event timestamp in milliseconds.
func (d *devices) now() uint32 {
	// #nosec G115 -- Wayland event times are milliseconds that wrap at 32 bits by definition.
	return uint32((time.Since(d.start) + d.skew).Milliseconds())
}

// advance moves later event times ahead by gap.
func (d *devices) advance(gap time.Duration) { d.skew += gap }

// uploadKeymap sends the current keymap to the virtual keyboard.
func (d *devices) uploadKeymap() error {
	text := d.keys.text()
	file, err := memFile("kago-keymap", []byte(text+"\x00"))
	if err != nil {
		return err
	}
	defer file.Close()
	// #nosec G115 -- The keymap holds at most maxExtra keys beyond a few lines, far below 4 GiB.
	return d.w.c.send(d.keyboard, vkKeymap, (&args{}).uint(keymapFormatXKB).fd(int(file.Fd())).uint(uint32(len(text)+1)))
}

// key sends one key event for a key name or character, growing the keymap
// first when the character is outside it.
func (d *devices) key(name string, state uint32) (key, error) {
	k, grew, err := d.keys.lookup(name)
	if err != nil {
		return key{}, err
	}
	if grew {
		if err := d.uploadKeymap(); err != nil {
			return key{}, err
		}
	}
	return k, d.sendKey(k.code, state)
}

func (d *devices) sendKey(code, state uint32) error {
	return d.w.c.send(d.keyboard, vkKey, (&args{}).uint(d.now()).uint(code).uint(state))
}

// moveTo puts the pointer at layout point (x, y) of a layout of the given extent.
func (d *devices) moveTo(x, y, width, height int) error {
	if x < 0 || y < 0 || x >= width || y >= height {
		return fmt.Errorf("point %d,%d lies outside the %dx%d output", x, y, width, height)
	}
	// #nosec G115 -- The point was checked to lie in 0..width and 0..height, and driver.CheckSize bounds both.
	a := (&args{}).uint(d.now()).uint(uint32(x)).uint(uint32(y)).uint(uint32(width)).uint(uint32(height))
	if err := d.w.c.send(d.pointer, pointerMotionAbsolute, a); err != nil {
		return err
	}
	return d.frame()
}

func (d *devices) button(code, state uint32) error {
	if err := d.w.c.send(d.pointer, pointerButton, (&args{}).uint(d.now()).uint(code).uint(state)); err != nil {
		return err
	}
	return d.frame()
}

// wheel scrolls notches on one axis; positive is down or right.
func (d *devices) wheel(axis uint32, notches int) error {
	if err := d.w.c.send(d.pointer, pointerAxisSource, (&args{}).uint(axisSourceWheel)); err != nil {
		return err
	}
	a := (&args{}).uint(d.now()).uint(axis).int(fixedFrom(float64(notches * wheelStep))).int(int32(notches))
	if err := d.w.c.send(d.pointer, pointerAxisDiscrete, a); err != nil {
		return err
	}
	return d.frame()
}

func (d *devices) frame() error { return d.w.c.send(d.pointer, pointerFrame, nil) }

// frameShape collects the events of one screencopy frame.
type frameShape struct {
	format, width, height, stride, flags uint32
	offered, done, ready, failed         bool
}

func (f *frameShape) on(msg message) error {
	rd := reader{b: msg.body}
	switch msg.opcode {
	case frameEventBuffer:
		format, width, height, stride := rd.uint(), rd.uint(), rd.uint(), rd.uint()
		if rd.err == nil && (format == shmFormatXRGB8888 || format == shmFormatARGB8888) && !f.offered {
			f.format, f.width, f.height, f.stride, f.offered = format, width, height, stride, true
		}
	case frameEventBufferDone:
		f.done = true
	case frameEventFlags:
		f.flags = rd.uint()
	case frameEventReady:
		f.ready = true
	case frameEventFailed:
		f.failed = true
	}
	return rd.err
}

// capture copies the layout region r of the output into an RGBA image.
func (d *devices) capture(ctx context.Context, r rect) (*image.RGBA, error) {
	var img *image.RGBA
	request := func(frame uint32) *args {
		return (&args{}).uint(frame).int(0).uint(d.output).int(int32(r.X)).int(int32(r.Y)).int(int32(r.Width)).int(int32(r.Height))
	}
	err := d.copyFrame(ctx, screencopyCaptureRegion, request, frameCopy, func(f *frameShape, pixels []byte) {
		img = toRGBA(pixels, int(f.width), int(f.height), int(f.stride), f.flags&frameFlagYInvert != 0)
	})
	return img, err
}

// copyFrame asks the compositor for a frame with the capture request,
// copies it into shared memory with the copy request and hands the pixels
// to done. A copy_with_damage request returns only once the output changed.
func (d *devices) copyFrame(ctx context.Context, capture uint16, request func(uint32) *args, copyOp uint16, done func(*frameShape, []byte)) error {
	frame := d.w.c.newID()
	var f frameShape
	d.w.handlers[frame] = f.on
	defer func() {
		delete(d.w.handlers, frame)
		_ = d.w.c.send(frame, frameDestroy, nil)
	}()
	if err := d.w.c.send(d.screencopy, capture, request(frame)); err != nil {
		return err
	}
	for !f.done && !f.failed {
		if err := d.w.dispatch(ctx); err != nil {
			return err
		}
	}
	if f.failed || !f.offered {
		return errors.New("the compositor offered no shared-memory buffer for the capture")
	}
	pixels, buffer, release, err := d.shmBuffer(f.width, f.height, f.stride, f.format)
	if err != nil {
		return err
	}
	defer release()
	if err := d.w.c.send(frame, copyOp, (&args{}).uint(buffer)); err != nil {
		return err
	}
	for !f.ready && !f.failed {
		if err := d.w.dispatch(ctx); err != nil {
			return err
		}
	}
	if f.failed {
		return errors.New("the compositor failed to copy the frame")
	}
	done(&f, pixels)
	return nil
}

// shmBuffer creates a shared-memory buffer and returns its mapped bytes,
// its object id and a function that frees it.
func (d *devices) shmBuffer(width, height, stride, format uint32) ([]byte, uint32, func(), error) {
	size := int(stride) * int(height)
	if size <= 0 || int(stride) < int(width)*4 || stride > maxStride || height > driver.MaxSide {
		return nil, 0, nil, fmt.Errorf("the compositor offered a %dx%d buffer with stride %d", width, height, stride)
	}
	file, err := memFile("kago-capture", nil)
	if err != nil {
		return nil, 0, nil, err
	}
	defer file.Close()
	if err := file.Truncate(int64(size)); err != nil {
		return nil, 0, nil, err
	}
	pixels, err := unix.Mmap(int(file.Fd()), 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("map capture buffer: %w", err)
	}
	pool, buffer := d.w.c.newID(), d.w.c.newID()
	release := func() {
		_ = d.w.c.send(buffer, bufferDestroy, nil)
		_ = d.w.c.send(pool, poolDestroy, nil)
		_ = unix.Munmap(pixels)
	}
	err = errors.Join(
		d.w.c.send(d.shm, shmCreatePool, (&args{}).uint(pool).fd(int(file.Fd())).int(int32(size))),
		// #nosec G115 -- The checks above bound stride and height, and width by stride.
		d.w.c.send(pool, poolCreateBuffer, (&args{}).uint(buffer).int(0).int(int32(width)).int(int32(height)).int(int32(stride)).uint(format)),
	)
	if err != nil {
		release()
		return nil, 0, nil, err
	}
	return pixels, buffer, release, nil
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

// memFile returns an anonymous memory file holding data.
func memFile(name string, data []byte) (*os.File, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("create shared memory: %w", err)
	}
	file := os.NewFile(uintptr(fd), name)
	if len(data) > 0 {
		if _, err := file.Write(data); err != nil {
			return nil, errors.Join(err, file.Close())
		}
	}
	return file, nil
}
