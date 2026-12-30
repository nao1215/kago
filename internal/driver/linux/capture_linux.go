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
	"sync/atomic"
	"time"

	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/shape"
	"github.com/jezek/xgb/xproto"

	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
	"github.com/nao1215/kago/internal/gui"
)

// captureStats counts the frames Capture read and the nanoseconds it took,
// for Inspect.
type captureStats struct {
	count atomic.Uint64
	nanos atomic.Int64
}

// Capture reads the selected client's actual bounds and owned overlapping clients.
func (s *session) Capture(ctx context.Context) (frame *image.RGBA, err error) {
	start := time.Now()
	defer func() { s.captures.count.Add(1); s.captures.nanos.Add(time.Since(start).Nanoseconds()) }()
	err = s.bounded(ctx, func(ctx context.Context) error {
		frame, err = s.capture(ctx)
		return err
	})
	return frame, err
}

func (s *session) capture(ctx context.Context) (*image.RGBA, error) {
	var frame *image.RGBA
	err := kit.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		if err := s.refreshTarget(ctx); err != nil {
			return false, err
		}
		var err error
		frame, err = s.readRepaired(ctx, s.captureClients)
		if err == nil {
			s.sel.captured = s.sel.window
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
	return frame, nil
}

// readRepaired returns the frame read returns once every border repair
// announced before the call finished; a failed repair fails it, because it
// can leave the frame black.
func (s *session) readRepaired(ctx context.Context, read func() (*image.RGBA, error)) (*image.RGBA, error) {
	if err := s.loop.repairs.settled(ctx); err != nil {
		return nil, err
	}
	return read()
}

func (s *session) captureClients() (*image.RGBA, error) {
	frame, err := s.captureDrawable(s.sel.window)
	if err != nil {
		return nil, err
	}
	// A client can publish its minimum size after the requested size was confirmed.
	if s.sel.window == s.sel.subject && (frame.Rect.Dx() != s.Width || frame.Rect.Dy() != s.Height) {
		if _, err := s.sizeObservation(s.Width, s.Height); err != nil {
			return nil, err
		}
	}
	windows, err := s.clientWindows(s.root, 0)
	if err != nil {
		return nil, err
	}
	above := false
	for _, window := range windows {
		if window.id == s.sel.window {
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
	if gui.CheckSize(width, height) != nil {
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
	origin, err := xproto.TranslateCoordinates(s.conn, window, s.sel.window, 0, 0).Reply()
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
	if err := s.applyShape(window, overlay); err != nil {
		return err
	}
	blend(frame, overlay, bounds.Min)
	return nil
}

// applyShape clears the pixels of overlay, the contents of window, outside
// the window's SHAPE bounding region: the windows below show there.
func (s *session) applyShape(window xproto.Window, overlay *image.RGBA) error {
	extents, err := shape.QueryExtents(s.conn, window).Reply()
	if err != nil || !extents.BoundingShaped {
		return err
	}
	region, err := shape.GetRectangles(s.conn, window, shape.SkBounding).Reply()
	if err != nil {
		return err
	}
	clipToRegion(overlay, region.Rectangles)
	return nil
}

// clipToRegion clears the pixels of img outside the union of rectangles,
// which are relative to the origin of img's bounds.
func clipToRegion(img *image.RGBA, rectangles []xproto.Rectangle) {
	inside := image.NewAlpha(img.Rect)
	for _, r := range rectangles {
		area := image.Rect(int(r.X), int(r.Y), int(r.X)+int(r.Width), int(r.Y)+int(r.Height)).Add(img.Rect.Min)
		draw.Draw(inside, area, image.Opaque, image.Point{}, draw.Src)
	}
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
			if inside.AlphaAt(x, y).A == 0 {
				i := img.PixOffset(x, y)
				clear(img.Pix[i : i+4])
			}
		}
	}
}
func blend(frame, overlay *image.RGBA, origin image.Point) {
	draw.Draw(frame, overlay.Bounds().Add(origin), overlay, overlay.Bounds().Min, draw.Over)
}

// watchDamage subscribes to damage and shape changes of window once per
// lifetime of the window.
func (s *session) watchDamage(window xproto.Window) error {
	s.forgetDestroyed()
	if s.windows.watched[window] {
		return nil
	}
	if err := s.track(window); err != nil {
		return err
	}
	// A shape change alone, such as a popup that grows its rounded
	// corners, changes the capture too.
	if err := shape.SelectInputChecked(s.conn, window, true).Check(); err != nil {
		return err
	}
	id, err := damage.NewDamageId(s.conn)
	if err != nil {
		return err
	}
	if err := damage.CreateChecked(s.conn, id, xproto.Drawable(window), damage.ReportLevelRawRectangles).Check(); err != nil {
		return err
	}
	s.windows.watched[window] = true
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
