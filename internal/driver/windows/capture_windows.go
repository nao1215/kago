//go:build windows

package windows

import (
	"bytes"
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
// areas, not their frames. A window that reports another DPI than the
// monitor's is rendered at its own scale and stretched to its client area.
// The screen is only compared with the frame, as witnessed describes.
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
		if err := s.checkDPI(); err != nil {
			return err
		}
		frame, err = s.seen.witnessed(func() (*image.RGBA, error) {
			return composite(ctx, w, windows, s.dpi)
		}, func() (*image.RGBA, error) {
			return screenRegion(w.client)
		})
		return err
	})
	return frame, err
}

// captureTries bounds the renders of one capture, and equalRenders is how
// many in a row count without the screen.
const (
	captureTries = 5
	equalRenders = 3
)

// witness remembers the last frame it vouched for: a render equal to it needs
// no look at the screen, which takes longer than the render. Most captures of
// a settling window are.
type witness struct {
	size image.Point
	pix  []byte
}

// knows reports whether frame is the last one vouched for.
func (w *witness) knows(frame *image.RGBA) bool {
	return w.pix != nil && w.size == frame.Rect.Size() && bytes.Equal(w.pix, frame.Pix)
}

// vouch remembers a copy of frame, which belongs to the caller, and returns frame.
func (w *witness) vouch(frame *image.RGBA) *image.RGBA {
	w.size, w.pix = frame.Rect.Size(), append(w.pix[:0], frame.Pix...)
	return frame
}

// witnessed returns a render of a window that the screen vouches for.
// PrintWindow now and then returns a frame that is white from the top to
// some pixel, while the screen shows the whole window: 83 of 19,400 captures
// of a gpui window on windows-2025 (2026-12-24). So a render counts when the
// screen shows the same. When the screen cannot tell, as with another
// program's window or the frame of a dialog over it, equalRenders equal
// renders in a row count; two are too few, as 1 of 82 white frames was
// followed by one white to the same pixel. A window that keeps changing
// meets neither, and its render nearest to the screen is returned. That one
// can still be white, as 1 of 15 such captures was; settling sees it as one
// more change, and a shot follows settling.
func (w *witness) witnessed(render, screen func() (*image.RGBA, error)) (*image.RGBA, error) {
	var last, nearest *image.RGBA
	equal, fewest := 0, 0
	for range captureTries {
		frame, err := render()
		if err != nil {
			return nil, err
		}
		if w.knows(frame) {
			return frame, nil
		}
		// A screen that cannot be read vouches for nothing.
		differing := frame.Rect.Dx() * frame.Rect.Dy()
		if shown, err := screen(); err == nil {
			differing = differingInside(frame, shown)
		}
		if differing == 0 {
			return w.vouch(frame), nil
		}
		if last != nil && last.Rect == frame.Rect && bytes.Equal(last.Pix, frame.Pix) {
			equal++
		} else {
			equal = 1
		}
		if equal == equalRenders {
			return w.vouch(frame), nil
		}
		if nearest == nil || differing <= fewest {
			nearest, fewest = frame, differing
		}
		last = frame
	}
	return nearest, nil
}

// differingInside counts the pixels in which a and b differ, the outermost
// ones aside, as the desktop draws the window's border over them. Images of
// different sizes, or with no pixel inside, differ in all of a.
func differingInside(a, b *image.RGBA) int {
	w, h := a.Rect.Dx(), a.Rect.Dy()
	if a.Rect.Size() != b.Rect.Size() || w <= 2 || h <= 2 {
		return w * h
	}
	count := 0
	for y := 1; y < h-1; y++ {
		i, j := y*a.Stride+4, y*b.Stride+4
		rowA, rowB := a.Pix[i:i+(w-2)*4], b.Pix[j:j+(w-2)*4]
		if bytes.Equal(rowA, rowB) {
			continue
		}
		for x := 0; x < len(rowA); x += 4 {
			if !bytes.Equal(rowA[x:x+4], rowB[x:x+4]) {
				count++
			}
		}
	}
	return count
}

// composite renders target and then, bottom to top, the shown windows above
// it in z order that overlap it, at the monitor's dpi. A window above it
// that closed or hid meanwhile is left out.
func composite(ctx context.Context, target appWindow, windows []appWindow, dpi int) (*image.RGBA, error) {
	if err := driver.CheckSize(target.client.Dx(), target.client.Dy()); err != nil {
		return nil, fmt.Errorf("window %#x client area: %w", target.hwnd, err)
	}
	frame := image.NewRGBA(image.Rectangle{Max: target.client.Size()})
	for i, w := range stack(target, windows) {
		img, err := render(ctx, w, dpi)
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

// render returns the client area of w as PrintWindow draws it, in the
// device pixels of the monitor's dpi. PrintWindow waits for the window's
// thread, so it runs apart and render returns when ctx ends first; the
// abandoned call frees its bitmap when it returns.
func render(ctx context.Context, w appWindow, dpi int) (*image.RGBA, error) {
	type result struct {
		img *image.RGBA
		err error
	}
	done := make(chan result, 1)
	go func() {
		img, err := printClient(w.hwnd, w.client.Size(), dpi)
		done <- result{img, err}
	}()
	select {
	case r := <-done:
		return r.img, r.err
	case <-ctx.Done():
		return nil, fmt.Errorf("window %#x did not render within the operation timeout: %w", w.hwnd, ctx.Err())
	}
}

// printClient renders the client area of h, size in the device pixels of
// the monitor's dpi. For a window that reports another DPI, PrintWindow
// drew only that DPI's share of the client area: Tk, reporting 96 DPI on
// the 125% runner, filled the top left 640x480 of its 800x600 client area
// and left the rest black (crossplatform run 48934940369). Such a window
// renders at size scaled to its own DPI and is stretched to size.
func printClient(h win.HWND, size image.Point, dpi int) (*image.RGBA, error) {
	// #nosec G115 -- A DPI is far below the range of int.
	own := int(value(procGetDpiForWindow, uintptr(h)))
	if own == 0 || own == dpi {
		return printWindow(h, size.X, size.Y)
	}
	logical := image.Pt((size.X*own+dpi/2)/dpi, (size.Y*own+dpi/2)/dpi)
	img, err := printWindow(h, logical.X, logical.Y)
	if err != nil {
		return nil, err
	}
	return stretch(img, size), nil
}

// stretch scales src to size with bilinear filtering, sampling src at the
// center of every target pixel.
func stretch(src *image.RGBA, size image.Point) *image.RGBA {
	dst := image.NewRGBA(image.Rectangle{Max: size})
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	// axis returns the two source indexes around target index i and the
	// weight of the second, in 1/256.
	axis := func(i, from, to int) (int, int, int) {
		// The center of target pixel i in source pixels, times 256*to*2.
		pos := (2*i+1)*from*256 - to*256
		if pos < 0 {
			pos = 0
		}
		lo, frac := pos/(2*to*256), pos%(2*to*256)*256/(2*to*256)
		hi := min(lo+1, from-1)
		return lo, hi, frac
	}
	for y := range size.Y {
		y0, y1, fy := axis(y, sh, size.Y)
		for x := range size.X {
			x0, x1, fx := axis(x, sw, size.X)
			out := dst.Pix[y*dst.Stride+x*4:]
			for c := range 4 {
				at := func(px, py int) int { return int(src.Pix[py*src.Stride+px*4+c]) }
				top := at(x0, y0)*(256-fx) + at(x1, y0)*fx
				bottom := at(x0, y1)*(256-fx) + at(x1, y1)*fx
				// #nosec G115 -- A weighted mean of bytes stays a byte.
				out[c] = byte((top*(256-fy) + bottom*fy + 1<<15) >> 16)
			}
		}
	}
	return dst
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
// sample, and when a sample fails, until ctx ends; it runs on s.sampling,
// which closes Changes after it. It reads the screen, not the windows, so
// the application handles no message for it. Window events signal Changes
// as well, through the monitor.
func (s *session) watch(ctx context.Context) error {
	var last uint64
	return poll(ctx, func() (bool, error) {
		sum, err := s.sample()
		if err != nil || sum != last {
			last = sum
			s.sampling.Notify()
		}
		return false, nil
	}, nil)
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
