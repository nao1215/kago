package engine

import (
	"bytes"
	"context"
	"image"
	"sync/atomic"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/flight"
)

// attach makes d, recording its calls into a new flight recording, the
// driver the execution drives, and resolves the optional interfaces of d
// once: the frame count, the posting time and the state.
func (e *execution) attach(d driver.Driver) {
	if watcher, ok := d.(driver.FrameWatcher); ok {
		e.frames.samples = watcher.FrameCounter()
	}
	if poster, ok := d.(driver.Poster); ok {
		e.poster = poster
	}
	e.evidence.Recorder = flight.New()
	if inspector, ok := d.(driver.Inspector); ok {
		e.evidence.inspector = inspector
	}
	if recordable, ok := d.(driver.Recordable); ok {
		recordable.Record(e.evidence.Event)
	}
	e.device = flight.Wrap(d, e.evidence.Recorder)
}

// capture returns the selected window's frame. A frame that differs from
// the one before becomes the screen's frame and goes into the recording.
// Every capture of the engine goes through it, or a shot cannot tell an
// input that changed nothing.
func (e *execution) capture(ctx context.Context) (*image.RGBA, error) {
	start := time.Now()
	img, err := e.device.Capture(ctx)
	var kept *image.RGBA
	if img != nil && e.frames.observe(img) {
		kept = e.frames.last
	}
	e.evidence.Captured(start, err, img, kept)
	return img, err
}

// posted returns when the driver began posting the last input, when it
// reports that.
func (e *execution) posted() (time.Time, bool) {
	if e.poster == nil {
		return time.Time{}, false
	}
	return e.poster.Posted()
}

// inspect returns the driver's state when the driver offers it.
func (e *execution) inspect(ctx context.Context) (map[string]any, error) {
	if e.evidence.inspector == nil {
		return nil, nil
	}
	return e.evidence.inspector.Inspect(ctx)
}

// frames tracks subject dimensions, references and changes between captures.
// Only the engine's goroutine uses it.
type frames struct {
	// size is the current logical subject size. app.Size stays the launch size.
	size [2]int
	// references holds only captures with an outstanding same_as.
	references map[string]*reference
	// last is a copy of the last capture that differed from the one before.
	last *image.RGBA
	// serial counts the captures that differed from the one before.
	serial uint64
	// samples is the count of a driver that samples frames between
	// captures, or nil.
	samples *atomic.Uint64
	// shot is the stamp of the settled launch frame or of the last matching
	// subject shot, zero when unknown.
	shot frameStamp
	// inputSinceShot records input delivered since that frame.
	inputSinceShot bool
	// reaction is the settling of the step before, when that step was a
	// subject input that settled; the next step reads it, and every step
	// clears it.
	reaction *pendingReaction
}

// frameStamp tracks both captured frames and changes sampled between captures.
type frameStamp struct {
	frame   uint64
	sampled uint64
}

// observe makes a copy of img the last frame when it differs from it, and
// reports whether it did. A different stride or size counts as a
// difference: the same bytes can show other pixels.
func (f *frames) observe(img *image.RGBA) bool {
	if prev := f.last; prev != nil && prev.Rect == img.Rect && prev.Stride == img.Stride && bytes.Equal(prev.Pix, img.Pix) {
		return false
	}
	f.last = &image.RGBA{Pix: bytes.Clone(img.Pix), Stride: img.Stride, Rect: img.Rect}
	f.serial++
	return true
}

// sampled reads the count of a driver that samples frames.
func (f *frames) sampled() (uint64, bool) {
	if f.samples == nil {
		return 0, false
	}
	return f.samples.Load(), true
}

// stamp identifies the screen now.
func (f *frames) stamp() frameStamp {
	sampled, _ := f.sampled()
	return frameStamp{frame: f.serial, sampled: sampled}
}

// settled marks captured as the frame later input is expected to change.
func (f *frames) settled(captured frameStamp) {
	f.shot = captured
	f.inputSinceShot = false
}

// unchangedAfterInput reports input since the settled frame that left the
// screen as that frame showed it.
func (f *frames) unchangedAfterInput() bool { return f.unchangedAt(f.stamp()) }

// unchangedAt reports input since the settled frame that left the screen, as
// stamped at captured, as that frame showed it.
func (f *frames) unchangedAt(captured frameStamp) bool {
	return f.inputSinceShot && f.shot.frame != 0 && f.shot == captured
}
