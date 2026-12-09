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
// server on its own. Windows above it contribute their whole frames.
func (s *session) Capture(ctx context.Context) (frame *image.RGBA, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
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
		return err
	})
	return frame, err
}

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
		switch {
		case err == nil:
		case i > 0 && ctx.Err() == nil:
			// A window above the target closed after the listing.
			continue
		default:
			return nil, err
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
func (s *session) shoot(ctx context.Context, w appWindow) (img *image.RGBA, err error) {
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

// sampleInterval spaces the samples that signal Changes: each captures the
// application's shown windows, which takes the window server about 0.1 s a
// window.
const sampleInterval = 150 * time.Millisecond

// watch signals Changes whenever the application's windows, their frames
// or their pixels differ from the last sample, and when a sample fails,
// until ctx ends; then it closes Changes.
func (s *session) watch(ctx context.Context) {
	defer close(s.changes)
	var last uint64
	var sampled time.Time
	err := poll(ctx, func() (bool, error) {
		if time.Since(sampled) < sampleInterval {
			return false, nil
		}
		sampled = time.Now()
		sum, err := s.sample(ctx)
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

// sample hashes the application's shown windows, their frames and pixels.
func (s *session) sample(ctx context.Context) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	windows, err := s.listWindows(ctx)
	if err != nil {
		return 0, err
	}
	h := fnv.New64a()
	for _, w := range windows {
		if !w.shown {
			continue
		}
		img, err := s.shoot(ctx, w)
		if err != nil {
			return 0, fmt.Errorf("sampling window %d: %w", w.id, err)
		}
		h.Write(fmt.Appendf(nil, "%d %v;", w.id, w.frame))
		h.Write(img.Pix)
	}
	return h.Sum64(), nil
}
