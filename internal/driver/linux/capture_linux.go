//go:build linux

package linux

import (
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"math/bits"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/xproto"
)

// Capture composites owned X11 client windows within the main client bounds.
func (s *session) Capture(ctx context.Context) (*image.RGBA, error) {
	start := time.Now()
	defer func() { s.captureCount.Add(1); s.captureNanos.Add(time.Since(start).Nanoseconds()) }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	frame, err := s.captureDrawable(s.window, s.width, s.height)
	if err != nil {
		return nil, err
	}
	windows, err := s.ownedWindows(s.root, 0)
	if err != nil {
		return nil, err
	}
	above := false
	for _, window := range windows {
		if window == s.window {
			above = true
			continue
		}
		if !above {
			continue
		}
		if err := s.captureOverlay(window, frame); err != nil && !vanishedWindow(err) {
			return nil, err
		}
	}
	return frame, nil
}
func (s *session) captureDrawable(window xproto.Window, width, height int) (*image.RGBA, error) {
	if width < 1 || height < 1 || width > 8192 || height > 8192 || width*height > 32_000_000 {
		return nil, fmt.Errorf("unsupported drawable size %dx%d", width, height)
	}
	// #nosec G115 -- Client dimensions are bounded at launch; RGB components are normalized to 0..255.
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

func (s *session) ownedWindows(parent xproto.Window, depth int) ([]xproto.Window, error) {
	if depth > 8 {
		return nil, fmt.Errorf("X11 window tree exceeds eight levels")
	}
	tree, err := xproto.QueryTree(s.conn, parent).Reply()
	if err != nil {
		return nil, err
	}
	var windows []xproto.Window
	for _, window := range tree.Children {
		attrs, err := xproto.GetWindowAttributes(s.conn, window).Reply()
		if err != nil || attrs.MapState != xproto.MapStateViewable {
			continue
		}
		prop, err := xproto.GetProperty(s.conn, false, window, s.pidAtom, xproto.AtomCardinal, 0, 1).Reply()
		if err != nil {
			continue
		}
		// #nosec G115 -- Process IDs are positive OS identifiers in the X11 CARDINAL range.
		if len(prop.Value) == 4 && xgb.Get32(prop.Value) == uint32(s.app.PID()) {
			windows = append(windows, window)
			continue
		}
		children, err := s.ownedWindows(window, depth+1)
		if err != nil && !vanishedWindow(err) {
			return nil, err
		}
		windows = append(windows, children...)
	}
	return windows, nil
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
	overlay, err := s.captureDrawable(window, int(geometry.Width), int(geometry.Height))
	if err != nil {
		return err
	}
	composite(frame, overlay, bounds.Min)
	return nil
}
func composite(frame, overlay *image.RGBA, origin image.Point) {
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

func vanishedWindow(err error) bool {
	switch err.(type) {
	case xproto.WindowError, xproto.DrawableError:
		return true
	default:
		return false
	}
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
