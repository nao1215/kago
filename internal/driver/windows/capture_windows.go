//go:build windows

package windows

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/draw"
	"slices"
	"unsafe"

	"github.com/nao1215/kago/internal/driver"
	win "golang.org/x/sys/windows"
)

// Capture returns the client area of the addressed window with the
// application's windows above it drawn over it, each from its own content:
// other programs' windows, the pointer and the desktop never appear. Each
// window is rendered with PrintWindow and PW_RENDERFULLCONTENT, which also
// renders DirectComposition content. Other windows contribute their client
// areas, not their frames.
func (s *session) Capture(ctx context.Context) (frame *image.RGBA, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		w, err := s.target(ctx)
		if err != nil {
			return err
		}
		s.sel.captured = w.hwnd
		windows, err := s.listWindows()
		if err != nil {
			return err
		}
		frame, err = composite(ctx, w, windows)
		return err
	})
	return frame, err
}

// composite renders target and then, bottom to top, the shown windows above
// it in z order that overlap it. A window above it that closed or hid
// meanwhile is left out.
func composite(ctx context.Context, target appWindow, windows []appWindow) (*image.RGBA, error) {
	if err := driver.CheckSize(target.client.Dx(), target.client.Dy()); err != nil {
		return nil, fmt.Errorf("window %#x client area: %w", target.hwnd, err)
	}
	frame := image.NewRGBA(image.Rectangle{Max: target.client.Size()})
	for i, w := range stack(target, windows) {
		img, err := render(ctx, w)
		switch {
		case err == nil:
		case i > 0 && ctx.Err() == nil && !win.IsWindowVisible(w.hwnd):
			// A window above the target closed or hid after the listing.
			continue
		default:
			return nil, err
		}
		draw.Draw(frame, w.client.Sub(target.client.Min), img, image.Point{}, draw.Src)
	}
	return frame, nil
}

// stack returns target and then, bottom to top, the shown windows above it
// in z order, the topmost first in windows, that overlap it.
func stack(target appWindow, windows []appWindow) []appWindow {
	above := windows
	if i := slices.IndexFunc(windows, func(w appWindow) bool { return w.hwnd == target.hwnd }); i >= 0 {
		above = windows[:i]
	}
	layers := []appWindow{target}
	for _, w := range slices.Backward(above) {
		if w.shown && w.client.Overlaps(target.client) {
			layers = append(layers, w)
		}
	}
	return layers
}

// render returns the client area of w as PrintWindow draws it. PrintWindow
// waits for the window's thread, so it runs apart and render returns when
// ctx ends first; the abandoned call frees its bitmap when it returns.
func render(ctx context.Context, w appWindow) (*image.RGBA, error) {
	type result struct {
		img *image.RGBA
		err error
	}
	done := make(chan result, 1)
	go func() {
		img, err := printWindow(w.hwnd, w.client.Dx(), w.client.Dy())
		done <- result{img, err}
	}()
	select {
	case r := <-done:
		return r.img, r.err
	case <-ctx.Done():
		return nil, fmt.Errorf("window %#x did not render within the operation timeout: %w", w.hwnd, ctx.Err())
	}
}

// printWindow renders the client area of h, width by height pixels, into a
// top-down 32-bit bitmap and converts it to opaque RGBA.
func printWindow(h win.HWND, width, height int) (*image.RGBA, error) {
	return withBitmap(width, height, func(dc uintptr) error {
		return check(procPrintWindow, uintptr(h), dc, printClientOnly|printFullContent)
	})
}

// withBitmap creates a memory device context holding a width by height
// bitmap, lets paint draw into it and returns the pixels.
func withBitmap(width, height int, paint func(dc uintptr) error) (img *image.RGBA, err error) {
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("empty bitmap %dx%d", width, height)
	}
	dc, err := call(procCreateCompatibleDC, 0)
	if dc == 0 {
		return nil, failure("CreateCompatibleDC", err)
	}
	defer func() { err = errors.Join(err, check(procDeleteDC, dc)) }()
	// #nosec G115 -- Sizes are bounded by driver.CheckSize or the screen.
	header := bitmapHeader{size: 40, width: int32(width), height: -int32(height), planes: 1, bits: 32}
	var bits *byte
	// #nosec G103 -- CreateDIBSection reads the header and writes the bits pointer.
	bitmap, err := call(procCreateDIBSection, dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		return nil, failure("CreateDIBSection", err)
	}
	defer func() { err = errors.Join(err, check(procDeleteObject, bitmap)) }()
	old := value(procSelectObject, dc, bitmap)
	err = paint(dc)
	value(procGdiFlush)
	value(procSelectObject, dc, old)
	if err != nil {
		return nil, err
	}
	// #nosec G103 -- The section holds width*height 32-bit pixels.
	pixels := unsafe.Slice(bits, width*height*4)
	img = image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(pixels); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = pixels[i+2], pixels[i+1], pixels[i], 0xff
	}
	return img, nil
}

// screenRegion copies a region of the screen as the desktop shows it.
func screenRegion(r image.Rectangle) (img *image.RGBA, err error) {
	screen, err := call(procGetDC, 0)
	if screen == 0 {
		return nil, failure("GetDC", err)
	}
	defer func() { err = errors.Join(err, check(procReleaseDC, 0, screen)) }()
	return withBitmap(r.Dx(), r.Dy(), func(dc uintptr) error {
		return check(procBitBlt, dc, 0, 0, uintptr(r.Dx()), uintptr(r.Dy()), screen, uintptr(r.Min.X), uintptr(r.Min.Y), copySource|copyLayered)
	})
}

// watch signals Changes whenever the application's shown windows, their
// places or the screen pixels under their client areas differ from the last
// sample, and when a sample fails, until ctx ends; then it closes Changes. It
// reads the screen, not the windows, so the application handles no message
// for it. Window events signal Changes as well, through the monitor.
func (s *session) watch(ctx context.Context) {
	defer close(s.changes)
	var last uint64
	err := poll(ctx, func() (bool, error) {
		sum, err := s.sample()
		if err != nil || sum != last {
			last = sum
			s.notify()
		}
		return false, nil
	}, nil)
	if !errors.Is(err, context.Canceled) {
		s.notify()
	}
}

// sample hashes the shown windows of the application, their client areas
// and the screen pixels there.
func (s *session) sample() (uint64, error) {
	windows, err := s.listWindows()
	if err != nil {
		return 0, err
	}
	h := fnv.New64a()
	for _, w := range windows {
		if !w.shown || w.client.Empty() {
			continue
		}
		img, err := screenRegion(w.client)
		if err != nil {
			return 0, fmt.Errorf("sampling window %#x: %w", w.hwnd, err)
		}
		h.Write(fmt.Appendf(nil, "%x %v;", w.hwnd, w.client))
		h.Write(img.Pix)
	}
	return h.Sum64(), nil
}

// notify signals Changes without blocking; one pending signal covers many changes.
func (s *session) notify() {
	select {
	case s.changes <- struct{}{}:
	default:
	}
}
