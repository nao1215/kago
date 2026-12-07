//go:build linux

package linux

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"math/bits"
	"time"

	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/driver"
)

// Capture reads the selected client's actual bounds and owned overlapping clients.
func (s *session) Capture(ctx context.Context) (frame *image.RGBA, err error) {
	start := time.Now()
	defer func() { s.captureCount.Add(1); s.captureNanos.Add(time.Since(start).Nanoseconds()) }()
	err = s.bounded(ctx, func(ctx context.Context) error {
		frame, err = s.capture(ctx)
		return err
	})
	return frame, err
}

func (s *session) capture(ctx context.Context) (*image.RGBA, error) {
	var frame *image.RGBA
	err := poll(ctx, windowPoll, func() (bool, error) {
		if err := s.refreshTarget(ctx); err != nil {
			return false, err
		}
		var err error
		frame, err = s.captureClients()
		if err == nil {
			s.capturedWindow = s.window
		}
		if err != nil && vanishedWindow(err) {
			return false, nil
		}
		return true, err
	}, func(err error) error {
		return fmt.Errorf("application client changed during frame capture: %w", err)
	})
	if err != nil {
		return nil, err
	}
	if err := s.takeRepaintError(); err != nil {
		return nil, err
	}
	return frame, nil
}
func (s *session) captureClients() (*image.RGBA, error) {
	frame, err := s.captureDrawable(s.window)
	if err != nil {
		return nil, err
	}
	// A client can publish its minimum size after the requested size was confirmed.
	if s.window == s.subject && (frame.Rect.Dx() != s.width || frame.Rect.Dy() != s.height) {
		if _, err := s.sizeObservation(s.width, s.height); err != nil {
			return nil, err
		}
	}
	windows, err := s.clientWindows(s.root, 0)
	if err != nil {
		return nil, err
	}
	above := false
	for _, window := range windows {
		if window.id == s.window {
			above = true
			continue
		}
		if !above {
			continue
		}
		if err := s.captureOverlay(window.id, frame); err != nil && !vanishedWindow(err) {
			return nil, err
		}
	}
	opaque(frame)
	return frame, nil
}

// opaque places a premultiplied frame over opaque black.
// Partially transparent pixels do not survive PNG encoding exactly; opaque ones do,
// so a capture compares equal to its approved file.
func opaque(frame *image.RGBA) {
	for i := 3; i < len(frame.Pix); i += 4 {
		frame.Pix[i] = 255
	}
}
func (s *session) captureDrawable(window xproto.Window) (*image.RGBA, error) {
	geometry, err := xproto.GetGeometry(s.conn, xproto.Drawable(window)).Reply()
	if err != nil {
		return nil, err
	}
	width, height := int(geometry.Width), int(geometry.Height)
	if driver.CheckSize(width, height) != nil {
		return nil, fmt.Errorf("unsupported drawable size %dx%d", width, height)
	}
	// #nosec G115 -- Client dimensions are bounded above.
	reply, err := xproto.GetImage(s.conn, xproto.ImageFormatZPixmap, xproto.Drawable(window), 0, 0, uint16(width), uint16(height), 0xffffffff).Reply()
	if err != nil {
		return nil, err
	}
	return decodeImage(xproto.Setup(s.conn), reply, width, height)
}

func decodeImage(setup *xproto.SetupInfo, reply *xproto.GetImageReply, width, height int) (*image.RGBA, error) {
	bpp, pad := 0, 0
	for _, format := range setup.PixmapFormats {
		if format.Depth == reply.Depth {
			bpp = int(format.BitsPerPixel)
			pad = int(format.ScanlinePad)
			break
		}
	}
	if (bpp != 24 && bpp != 32) || pad == 0 {
		return nil, fmt.Errorf("unsupported X11 pixel format %d/%d", bpp, pad)
	}
	var visual xproto.VisualInfo
	for _, depth := range setup.Roots[0].AllowedDepths {
		for _, v := range depth.Visuals {
			if v.VisualId == reply.Visual {
				visual = v
			}
		}
	}
	if visual.RedMask == 0 || visual.GreenMask == 0 || visual.BlueMask == 0 {
		return nil, fmt.Errorf("unsupported X11 visual")
	}
	stride := ((width*bpp + pad - 1) / pad) * (pad / 8)
	if len(reply.Data) < stride*height {
		return nil, fmt.Errorf("short X11 image")
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	if bpp == 32 && setup.ImageByteOrder == xproto.ImageOrderLSBFirst && visual.RedMask == 0xff0000 && visual.GreenMask == 0xff00 && visual.BlueMask == 0xff {
		copyBGRA(img, reply.Data, stride, reply.Depth == 32)
		return img, nil
	}
	for y := range height {
		for x := range width {
			offset := y*stride + x*bpp/8
			src := reply.Data[offset : offset+bpp/8]
			pixel := pixelValue(src, setup.ImageByteOrder == xproto.ImageOrderLSBFirst)
			i := img.PixOffset(x, y)
			img.Pix[i] = component(pixel, visual.RedMask)
			img.Pix[i+1] = component(pixel, visual.GreenMask)
			img.Pix[i+2] = component(pixel, visual.BlueMask)
			img.Pix[i+3] = 255
			if reply.Depth == 32 && ^(visual.RedMask|visual.GreenMask|visual.BlueMask) != 0 {
				img.Pix[i+3] = component(pixel, ^(visual.RedMask | visual.GreenMask | visual.BlueMask))
			}
		}
	}
	return img, nil
}
func component(pixel, mask uint32) byte {
	shift := bits.TrailingZeros32(mask)
	value := (pixel & mask) >> shift
	// #nosec G115 -- Client dimensions are bounded at launch; RGB components are normalized to 0..255.
	return byte(value * 255 / (mask >> shift))
}

func (s *session) captureOverlay(window xproto.Window, frame *image.RGBA) error {
	geometry, err := xproto.GetGeometry(s.conn, xproto.Drawable(window)).Reply()
	if err != nil {
		return err
	}
	origin, err := xproto.TranslateCoordinates(s.conn, window, s.window, 0, 0).Reply()
	if err != nil {
		return err
	}
	bounds := image.Rect(int(origin.DstX), int(origin.DstY), int(origin.DstX)+int(geometry.Width), int(origin.DstY)+int(geometry.Height))
	if bounds.Intersect(frame.Bounds()).Empty() {
		return nil
	}
	if err := s.watchDamage(window); err != nil {
		return err
	}
	overlay, err := s.captureDrawable(window)
	if err != nil {
		return err
	}
	blend(frame, overlay, bounds.Min)
	return nil
}
func blend(frame, overlay *image.RGBA, origin image.Point) {
	draw.Draw(frame, overlay.Bounds().Add(origin), overlay, overlay.Bounds().Min, draw.Over)
}
func (s *session) watchDamage(window xproto.Window) error {
	if s.watched[window] {
		return nil
	}
	id, err := damage.NewDamageId(s.conn)
	if err != nil {
		return err
	}
	if err := damage.CreateChecked(s.conn, id, xproto.Drawable(window), damage.ReportLevelRawRectangles).Check(); err != nil {
		return err
	}
	s.watched[window] = true
	return nil
}

// vanishedWindow reports whether err is the X error of a window that is gone
// (BadWindow, BadDrawable) or cannot be read as asked (BadMatch).
func vanishedWindow(err error) bool {
	var window xproto.WindowError
	var drawable xproto.DrawableError
	var match xproto.MatchError
	return errors.As(err, &window) || errors.As(err, &drawable) || errors.As(err, &match)
}

func pixelValue(src []byte, little bool) uint32 {
	if little {
		var pixel uint32
		for i, b := range src {
			pixel |= uint32(b) << (8 * i)
		}
		return pixel
	}
	var buf [4]byte
	copy(buf[4-len(src):], src)
	return binary.BigEndian.Uint32(buf[:])
}

func copyBGRA(dst *image.RGBA, src []byte, stride int, alpha bool) {
	for y := 0; y < dst.Rect.Dy(); y++ {
		input := src[y*stride : y*stride+dst.Rect.Dx()*4]
		output := dst.Pix[y*dst.Stride : y*dst.Stride+dst.Rect.Dx()*4]
		for i := 0; i < len(input); i += 4 {
			output[i], output[i+1], output[i+2], output[i+3] = input[i+2], input[i+1], input[i], 255
			if alpha {
				output[i+3] = input[i+3]
			}
		}
	}
}

// borderChanged records the border width of a top-level window and reports
// whether a known width changed.
func borderChanged(borders map[xproto.Window]uint16, window xproto.Window, width uint16) bool {
	old, known := borders[window]
	borders[window] = width
	return known && old != width
}

// repaint exposes window and every descendant so their clients paint again.
//
// XWayland flips a window-sized Present pixmap onto a top-level window even
// while the window still has an X11 border. When the window manager then
// removes the border, which moves the interior by the border width, XWayland
// shows the window black, in GetImage and on the compositor alike, and the
// client's next frame does not restore it. labwc removes the default
// one-pixel border of Xt clients such as xeyes right after they map, which
// races with their first flip. ClearArea with exposures set, sent after kago
// reads the ConfigureNotify, makes the clients paint a frame that stays.
// A window that is gone or input-only (BadWindow, BadDrawable, BadMatch)
// needs no repaint; every other error is returned.
func (s *session) repaint(window xproto.Window) error {
	if err := xproto.ClearAreaChecked(s.conn, true, window, 0, 0, 0, 0).Check(); err != nil && !vanishedWindow(err) {
		return err
	}
	tree, err := xproto.QueryTree(s.conn, window).Reply()
	if vanishedWindow(err) {
		return nil
	}
	if err != nil {
		return err
	}
	failures := make([]error, 0, len(tree.Children))
	for _, child := range tree.Children {
		failures = append(failures, s.repaint(child))
	}
	return errors.Join(failures...)
}

// recordRepaint repaints window off the event loop and keeps a failure for
// the next capture, whose frame the failed repaint can leave black.
func (s *session) recordRepaint(window xproto.Window) {
	err := s.repaint(window)
	if err == nil {
		return
	}
	s.repaintMu.Lock()
	defer s.repaintMu.Unlock()
	s.repaintErr = errors.Join(s.repaintErr, fmt.Errorf("repaint window %d after its border changed: %w", window, err))
}

// takeRepaintError returns and clears the repaint failures recorded since the last call.
func (s *session) takeRepaintError() error {
	s.repaintMu.Lock()
	defer s.repaintMu.Unlock()
	err := s.repaintErr
	s.repaintErr = nil
	return err
}
