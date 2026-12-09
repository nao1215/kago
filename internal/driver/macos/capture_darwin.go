//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/draw"
	"image/png"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
)

// screencapture captures one window from the window server's copy of it, so
// windows of other programs above it, the pointer and the desktop never
// appear.
const screencapture = "/usr/sbin/screencapture"

// Capture returns the client area of the addressed window with the
// application's windows above it drawn over it, each captured by the window
// server on its own. Windows above it contribute their whole frames. A
// window hidden or closed after it was found is waited for again.
func (s *session) Capture(ctx context.Context) (frame *image.RGBA, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		for {
			w, err := s.target(ctx)
			if err != nil {
				return err
			}
			s.sel.captured = w.id
			windows, err := s.listWindows(ctx)
			if err != nil {
				return err
			}
			frame, err = s.composite(ctx, w, windows)
			if err == nil || !strings.Contains(err.Error(), noImage) || ctx.Err() != nil || s.stillShown(ctx, w) {
				return err
			}
		}
	})
	return frame, err
}

// noImage is what the bridge says of a window without an image, as
// bridge.js words it.
const noImage = "has no image"

// composite draws target's client area and then, bottom to top, the shown
// windows above it that overlap it. A window above it that closed meanwhile
// is left out. Every pixel ends opaque: the rounded corners of a window are
// transparent in its capture.
func (s *session) composite(ctx context.Context, target appWindow, windows []appWindow) (*image.RGBA, error) {
	if err := driver.CheckSize(target.client.Dx(), target.client.Dy()); err != nil {
		return nil, fmt.Errorf("window %d client area: %w", target.id, err)
	}
	frame := image.NewRGBA(image.Rectangle{Max: target.client.Size()})
	for i, w := range stack(target, windows) {
		img, err := s.shoot(ctx, w)
		if err != nil {
			if i == 0 || ctx.Err() != nil || s.stillShown(ctx, w) {
				return nil, err
			}
			// A window above the target closed after the listing.
			continue
		}
		op := draw.Over
		if i == 0 {
			op = draw.Src
		}
		draw.Draw(frame, w.frame.Sub(target.client.Min), img, image.Point{}, op)
	}
	for i := 3; i < len(frame.Pix); i += 4 {
		frame.Pix[i] = 0xff
	}
	return frame, nil
}

// stillShown reports whether w is listed and shown, or cannot be told.
func (s *session) stillShown(ctx context.Context, w appWindow) bool {
	windows, err := s.listWindows(ctx)
	return err != nil || slices.ContainsFunc(windows, func(l appWindow) bool { return l.id == w.id && l.shown })
}

// stack returns target and then, bottom to top, the shown windows above it,
// the frontmost first in windows, that overlap its client area.
func stack(target appWindow, windows []appWindow) []appWindow {
	above := windows
	if i := slices.IndexFunc(windows, func(w appWindow) bool { return w.id == target.id }); i >= 0 {
		above = windows[:i]
	}
	layers := []appWindow{target}
	for _, w := range slices.Backward(above) {
		if w.shown && w.frame.Overlaps(target.client) {
			layers = append(layers, w)
		}
	}
	return layers
}

// shoot captures the frame of w, without its shadow, as RGBA of the
// frame's size in points: a display at another scale was refused by fit.
// The bridge copies the window from the window server; on a system
// without CGWindowListCreateImage every capture goes through screencapture
// instead. Any other failure is the capture's.
func (s *session) shoot(ctx context.Context, w appWindow) (*image.RGBA, error) {
	if !s.slowCapture.Load() {
		img, err := s.copyWindow(ctx, w)
		if err == nil || !strings.Contains(err.Error(), noWindowImage) {
			return img, err
		}
		s.slowCapture.Store(true)
	}
	return s.screencapture(ctx, w)
}

// noWindowImage is what the bridge says when the system has no
// CGWindowListCreateImage, as bridge.js words it.
const noWindowImage = "CGWindowListCreateImage is unavailable"

// copiedImage is a window image as the bridge copies it.
type copiedImage struct {
	// W is the width in pixels.
	W int `json:"w"`
	// H is the height in pixels.
	H int `json:"h"`
	// Stride is the number of bytes a row takes.
	Stride int `json:"stride"`
	// Bits is the number of bits a pixel takes.
	Bits int `json:"bits"`
	// Info is the CGBitmapInfo of the pixels.
	Info uint32 `json:"info"`
	// Data holds the rows, base64 encoded.
	Data []byte `json:"data"`
}

// The bitmap layout the bridge's copies use: 32-bit pixels, little endian,
// alpha first, so the bytes run blue, green, red, alpha.
const (
	byteOrderMask           = 0x7000
	byteOrder32Little       = 0x2000
	alphaInfoMask           = 0x1F
	alphaFirst              = 4
	alphaPremultipliedFirst = 2
	alphaNoneSkipFirst      = 6
)

// copyWindow captures w through the bridge.
func (s *session) copyWindow(ctx context.Context, w appWindow) (*image.RGBA, error) {
	var c copiedImage
	if err := s.bridge.call(ctx, "shoot", map[string]any{"window": w.id}, &c); err != nil {
		return nil, err
	}
	alpha := c.Info & alphaInfoMask
	if c.Bits != 32 || c.Info&byteOrderMask != byteOrder32Little || (alpha != alphaFirst && alpha != alphaPremultipliedFirst && alpha != alphaNoneSkipFirst) {
		return nil, fmt.Errorf("window %d: unknown pixel layout: %d bits, bitmap info %#x", w.id, c.Bits, c.Info)
	}
	if image.Pt(c.W, c.H) != w.frame.Size() || c.Stride < 4*c.W || len(c.Data) < c.Stride*(c.H-1)+4*c.W {
		return nil, fmt.Errorf("window %d: copy is %dx%d with %d bytes a row, the window is %v", w.id, c.W, c.H, c.Stride, w.frame.Size())
	}
	img := image.NewRGBA(image.Rect(0, 0, c.W, c.H))
	for y := range c.H {
		row, out := c.Data[y*c.Stride:], img.Pix[y*img.Stride:]
		for x := range c.W {
			out[4*x], out[4*x+1], out[4*x+2], out[4*x+3] = row[4*x+2], row[4*x+1], row[4*x], row[4*x+3]
		}
	}
	return img, nil
}

// screencapture captures w with the screencapture command.
func (s *session) screencapture(ctx context.Context, w appWindow) (img *image.RGBA, err error) {
	f, err := os.CreateTemp(s.bridge.dir, "window-*.png")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	defer func() { err = errors.Join(err, os.Remove(path)) }()
	if err := f.Close(); err != nil {
		return nil, err
	}
	if out, err := process.Run(ctx, s.bridge.dir, nil, screencapture, "-x", "-o", "-t", "png", "-l"+strconv.FormatUint(uint64(w.id), 10), path); err != nil {
		return nil, fmt.Errorf("screencapture of window %d: %w: %s", w.id, err, out)
	}
	// #nosec G304 -- The file is the capture kago wrote in its private directory.
	in, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	decoded, err := png.Decode(in)
	err = errors.Join(err, in.Close())
	if err != nil {
		return nil, fmt.Errorf("screencapture of window %d: %w", w.id, err)
	}
	if decoded.Bounds().Size() != w.frame.Size() {
		return nil, fmt.Errorf("screencapture of window %d is %v, the window is %v", w.id, decoded.Bounds().Size(), w.frame.Size())
	}
	img = image.NewRGBA(image.Rectangle{Max: w.frame.Size()})
	draw.Draw(img, img.Rect, decoded, decoded.Bounds().Min, draw.Src)
	return img, nil
}

// slowSampleInterval spaces the samples through screencapture, which takes
// the window server about 0.1 s a window; the bridge's samples follow
// pollInterval.
const slowSampleInterval = 150 * time.Millisecond

// watch signals Changes whenever the application's windows, their frames
// or their pixels differ from the last sample, and when a sample fails,
// until ctx ends; then it closes Changes.
func (s *session) watch(ctx context.Context) {
	defer close(s.changes)
	var last uint64
	var sampled time.Time
	err := poll(ctx, func() (bool, error) {
		if s.slowCapture.Load() && time.Since(sampled) < slowSampleInterval {
			return false, nil
		}
		sampled = time.Now()
		known := s.human.Load() != nil
		if s.humanInput(ctx) != nil && !known {
			// Wake a waiting engine; its next operation reports the input.
			s.notify()
		}
		sum, changed, err := s.sample(ctx)
		if err != nil || changed || sum != last {
			last = sum
			s.notify()
		}
		return false, nil
	}, nil)
	if !errors.Is(err, context.Canceled) {
		s.notify()
	}
}

// sample hashes the application's shown windows and their frames, and
// reports whether their pixels changed since the last sample: the bridge
// compares its copies, or, after a failed copy, the hash covers the pixels
// screencapture captured.
func (s *session) sample(ctx context.Context) (sum uint64, changed bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	windows, err := s.listWindows(ctx)
	if err != nil {
		return 0, false, err
	}
	h := fnv.New64a()
	var ids []uint32
	for _, w := range windows {
		if !w.shown {
			continue
		}
		ids = append(ids, w.id)
		h.Write(fmt.Appendf(nil, "%d %v;", w.id, w.frame))
		if !s.slowCapture.Load() {
			continue
		}
		img, err := s.screencapture(ctx, w)
		if err != nil {
			return 0, false, fmt.Errorf("sampling window %d: %w", w.id, err)
		}
		h.Write(img.Pix)
	}
	if !s.slowCapture.Load() && len(ids) > 0 {
		if err := s.bridge.call(ctx, "sample", map[string]any{"ids": ids}, &changed); err != nil {
			return 0, false, err
		}
	}
	return h.Sum64(), changed, nil
}
