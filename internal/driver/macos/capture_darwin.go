//go:build darwin

package macos

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/draw"
	"image/png"
	"os"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/process"
)

// screencapture captures one window from the window server's copy of it, so
// windows of other programs above it, the pointer and the desktop never
// appear.
const screencapture = "/usr/sbin/screencapture"

// Capture returns the client area of the addressed window with the
// application's windows above it drawn over it, each captured by the window
// server on its own. Windows above it contribute their whole frames. A
// window hidden or closed after it was found is waited for again, and a
// capture during which a window changed its size, as a dialog does while
// it zooms open, is taken again.
func (s *session) Capture(ctx context.Context) (frame *image.RGBA, err error) {
	var resized error
	err = s.bounded(ctx, func(ctx context.Context) error {
		return poll(ctx, func() (bool, error) {
			// Only the last attempt explains a timeout.
			resized = nil
			w, err := s.target(ctx)
			if err != nil {
				return false, err
			}
			s.sel.captured.Store(w.id)
			if _, err := s.checkScale(ctx); err != nil {
				return false, err
			}
			windows, err := s.listWindows(ctx)
			if err != nil {
				return false, err
			}
			frame, err = s.composite(ctx, w, windows)
			if errors.Is(err, errWindowGone) && !s.stillShown(ctx, w) {
				return false, nil
			}
			if errors.Is(err, errResized) {
				resized = err
				return false, nil
			}
			return err == nil, err
		}, func(err error) error {
			if resized != nil {
				return fmt.Errorf("%w; the last capture: %w", err, resized)
			}
			return err
		})
	})
	return frame, err
}

// errResized reports a window whose size changed between the listing and
// the window server's copy of it.
var errResized = errors.New("the window changed its size during the capture")

// composite draws target's client area and then, bottom to top, the shown
// windows above it that overlap it. A window above it that closed meanwhile
// is left out. Every pixel ends opaque: the rounded corners of a window are
// transparent in its capture.
func (s *session) composite(ctx context.Context, target appWindow, windows []appWindow) (*image.RGBA, error) {
	size := target.client.Size().Mul(s.pixels())
	if err := gui.CheckSize(size.X, size.Y); err != nil {
		return nil, fmt.Errorf("window %d client area in device pixels: %w", target.id, err)
	}
	frame := image.NewRGBA(image.Rectangle{Max: size})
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
		draw.Draw(frame, image.Rectangle{Min: w.frame.Min.Sub(target.client.Min).Mul(s.pixels()), Max: w.frame.Max.Sub(target.client.Min).Mul(s.pixels())}, img, image.Point{}, op)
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
	return kit.Stack(target, windows, func(w appWindow) bool { return w.id == target.id }, func(w appWindow) bool { return w.shown && w.frame.Overlaps(target.client) })
}

// shoot captures the frame of w, without its shadow, as RGBA of the
// frame's size in device pixels, s.pixels() a point. The window server's copy
// makes it; on a system without CGWindowListCreateImage, screencapture does.
func (s *session) shoot(ctx context.Context, w appWindow) (*image.RGBA, error) {
	if s.slowCapture.Load() {
		return s.screencapture(ctx, w)
	}
	return copyWindow(ctx, w, s.pixels())
}

// copiedImage is the layout of a window image's pixels.
type copiedImage struct {
	// W is the width in pixels.
	W int
	// H is the height in pixels.
	H int
	// Stride is the number of bytes a row takes.
	Stride int
	// Bits is the number of bits a pixel takes.
	Bits int
	// Info is the CGBitmapInfo of the pixels.
	Info uint32
}

// The bitmap layout of the window server's copies: 32-bit pixels, little endian,
// alpha first, so the bytes run blue, green, red, alpha.
const (
	byteOrderMask           = 0x7000
	byteOrder32Little       = 0x2000
	alphaInfoMask           = 0x1F
	alphaFirst              = 4
	alphaPremultipliedFirst = 2
	alphaNoneSkipFirst      = 6
)

// copyWindow captures w from the window server's copy of it at pixels
// pixels a point.
func copyWindow(ctx context.Context, w appWindow, pixels int) (*image.RGBA, error) {
	type copied struct {
		c   windowCopy
		err error
	}
	got, err := kit.Call(ctx, windowServer, func() copied {
		c, err := copyWindowImage(w.id, pixels)
		return copied{c, err}
	})
	if err == nil {
		err = got.err
	}
	c := got.c
	if err != nil {
		return nil, fmt.Errorf("window %d: %w", w.id, err)
	}
	if want := w.frame.Size().Mul(pixels); image.Pt(c.W, c.H) != want {
		return nil, fmt.Errorf("window %d: copy is %dx%d, the window is %v points, %v pixels: %w", w.id, c.W, c.H, w.frame.Size(), want, errResized)
	}
	img, err := c.rgba(c.data)
	if err != nil {
		return nil, fmt.Errorf("window %d: %w", w.id, err)
	}
	return img, nil
}

// rgba converts the copied pixels in data, blue, green, red and alpha each,
// to premultiplied RGBA. A layout without alpha is opaque; straight alpha
// is premultiplied.
func (c copiedImage) rgba(data []byte) (*image.RGBA, error) {
	alpha := c.Info & alphaInfoMask
	if c.Bits != 32 || c.Info&byteOrderMask != byteOrder32Little || (alpha != alphaFirst && alpha != alphaPremultipliedFirst && alpha != alphaNoneSkipFirst) {
		return nil, fmt.Errorf("unknown pixel layout: %d bits, bitmap info %#x", c.Bits, c.Info)
	}
	if c.W <= 0 || c.H <= 0 || c.Stride < 4*c.W || len(data) < c.Stride*(c.H-1)+4*c.W {
		return nil, fmt.Errorf("copy of %dx%d with %d bytes a row holds %d bytes", c.W, c.H, c.Stride, len(data))
	}
	img := image.NewRGBA(image.Rect(0, 0, c.W, c.H))
	for y := range c.H {
		row, out := data[y*c.Stride:y*c.Stride+4*c.W], img.Pix[y*img.Stride:y*img.Stride+4*c.W]
		for x := 0; x+4 <= len(row); x += 4 {
			b, g, r, a := row[x], row[x+1], row[x+2], row[x+3]
			switch alpha {
			case alphaNoneSkipFirst:
				a = 0xff
			case alphaFirst:
				r, g, b = premultiply(r, a), premultiply(g, a), premultiply(b, a)
			}
			out[x], out[x+1], out[x+2], out[x+3] = r, g, b, a
		}
	}
	return img, nil
}

// premultiply scales a straight colour channel by alpha.
func premultiply(c, a byte) byte {
	// #nosec G115 -- c*a/255 never exceeds 255.
	return byte((uint16(c)*uint16(a) + 127) / 255)
}

// screencapture captures w with the screencapture command.
func (s *session) screencapture(ctx context.Context, w appWindow) (img *image.RGBA, err error) {
	f, err := os.CreateTemp(s.dir, "window-*.png")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	defer func() { err = errors.Join(err, os.Remove(path)) }()
	if err := f.Close(); err != nil {
		return nil, err
	}
	if out, err := process.Run(ctx, s.dir, nil, screencapture, "-x", "-o", "-t", "png", "-l"+strconv.FormatUint(uint64(w.id), 10), path); err != nil {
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
	want := w.frame.Size().Mul(s.pixels())
	if decoded.Bounds().Size() != want {
		return nil, fmt.Errorf("screencapture of window %d is %v, the window is %v points, %v pixels", w.id, decoded.Bounds().Size(), w.frame.Size(), want)
	}
	img = image.NewRGBA(image.Rectangle{Max: want})
	draw.Draw(img, img.Rect, decoded, decoded.Bounds().Min, draw.Src)
	return img, nil
}

// slowSampleInterval spaces the samples through screencapture, which takes
// the window server about 0.1 s a window; copied samples follow
// pollInterval.
const slowSampleInterval = 150 * time.Millisecond

// watch signals Changes whenever the application's windows, their frames
// or their pixels differ from the last sample, and when a sample fails,
// until ctx ends; it runs on s.sampling, which closes Changes after it.
func (s *session) watch(ctx context.Context) error {
	// seen watches every shown window, frame the captured stack alone.
	var seen, frame sampler
	var sampled time.Time
	return poll(ctx, func() (bool, error) {
		if s.slowCapture.Load() && time.Since(sampled) < slowSampleInterval {
			return false, nil
		}
		sampled = time.Now()
		known := s.input.human.Load() != nil
		if s.humanInput() != nil && !known {
			// Wake a waiting engine; its next operation reports the input.
			s.sampling.Notify()
		}
		started := time.Now()
		sum, framed, err := s.sample(ctx)
		took := int64(time.Since(started))
		s.sampling.took(took)
		gap := sampleGap
		if s.slowCapture.Load() {
			gap = 0
		}
		changed := seen.changed(sum, started, gap) || err != nil
		moved := err == nil && frame.changed(framed, started, gap)
		if moved {
			s.sampling.frames.Add(1)
		}
		if changed {
			s.sampling.Notify()
		}
		s.Event("sample", map[string]any{"ms": float64(took) / 1e6, "changed": changed, "frame_changed": moved})
		return false, nil
	}, nil)
}

// windowWatch is the sampling that signals Changes: the goroutine that runs
// watch, the durations of its last and longest pass, which bound how soon
// Changes reports a change, and the count of changes of the captured stack
// that FrameCounter reports.
type windowWatch struct {
	kit.Watch
	last, longest atomic.Int64
	frames        atomic.Uint64
}

// took records the duration of a pass.
func (w *windowWatch) took(d int64) {
	w.last.Store(d)
	if d > w.longest.Load() {
		w.longest.Store(d)
	}
}

// sampleGap is the longest time between the starts of two samples that
// still counts as watching the windows. A frame shown for less than the gap
// can come and go between two samples, so a longer gap counts as a change,
// to Changes and the frame counter, and the engine starts its stable time again:
// a test client animating every 30 ms showed the same frame to two samples
// about 60 ms apart, and the engine took the animation for finished.
const sampleGap = 50 * time.Millisecond

// sampler remembers the last sample of the watch.
type sampler struct {
	sum     uint64
	started time.Time
}

// changed records the sum of a sample started at started and reports
// whether it differs from the last one or follows it by more than gap; a
// gap of 0 checks the sums alone.
func (p *sampler) changed(sum uint64, started time.Time, gap time.Duration) bool {
	late := gap > 0 && !p.started.IsZero() && started.Sub(p.started) > gap
	changed := sum != p.sum || late
	p.sum, p.started = sum, started
	return changed
}

// FrameCounter counts the samples whose captured stack, the window the
// last capture addressed and the shown windows above it that overlap it,
// differed from the sample before, or followed it by more than sampleGap.
// Before the first capture every shown window counts.
func (s *session) FrameCounter() *atomic.Uint64 { return &s.sampling.frames }

// sample hashes the application's shown windows, their frames and their
// pixels, and apart the captured stack, as FrameCounter defines it. A
// window without an image, hidden or closed since it was listed, counts by
// its frame alone.
func (s *session) sample(ctx context.Context) (all, framed uint64, err error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	windows, err := s.listed(ctx, true)
	if err != nil {
		return 0, 0, err
	}
	sums := map[uint32]uint64{}
	var shown []appWindow
	for _, w := range windows {
		if !w.shown {
			continue
		}
		sum, err := s.windowSum(ctx, w)
		if err != nil {
			return 0, 0, fmt.Errorf("sampling window %d: %w", w.id, err)
		}
		sums[w.id] = sum
		shown = append(shown, w)
	}
	return combine(shown, sums), combine(capturedStack(shown, s.sel.captured.Load()), sums), nil
}

// capturedStack returns, of the shown windows listed frontmost first,
// window id and the windows above it that overlap its frame, or all of
// them when id is not among them. The listing has no client areas, so the
// whole frame stands for the captured area.
func capturedStack(shown []appWindow, id uint32) []appWindow {
	i := slices.IndexFunc(shown, func(w appWindow) bool { return w.id == id })
	if i < 0 {
		return shown
	}
	target := shown[i]
	target.client = target.frame
	return stack(target, shown)
}

// samplePixels is the resolution the watch hashes at, on any display. On a
// HiDPI runner, hashing every backing pixel took a sample 55 ms at the
// median (2026-12-12), longer than sampleGap, so every sample counted as a
// change and the screen never settled. A change of one backing pixel
// vanishes in the downscale only when it moves the average of its four by
// less than one level; a capture still holds every backing pixel.
const samplePixels = 1

// windowSum hashes w's id, frame and pixels; a window without an image
// counts by its id and frame alone.
func (s *session) windowSum(ctx context.Context, w appWindow) (uint64, error) {
	h := fnv.New64a()
	h.Write(fmt.Appendf(nil, "%d %v;", w.id, w.frame))
	if s.slowCapture.Load() {
		img, err := s.screencapture(ctx, w)
		if err != nil {
			return 0, err
		}
		h.Write(img.Pix)
	} else {
		failed, err := kit.Call(ctx, windowServer, func() error {
			return withWindowImage(w.id, samplePixels, func(_ copiedImage, data []byte) { h.Write(data) })
		})
		if err == nil {
			err = failed
		}
		if err != nil && !errors.Is(err, errNoImage) {
			return 0, err
		}
	}
	return h.Sum64(), nil
}

// combine hashes the sums of windows in their order.
func combine(windows []appWindow, sums map[uint32]uint64) uint64 {
	h := fnv.New64a()
	for _, w := range windows {
		h.Write(binary.LittleEndian.AppendUint64(nil, sums[w.id]))
	}
	return h.Sum64()
}
