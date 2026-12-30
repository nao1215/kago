package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/frame/frametest"
)

func TestFramesObserveOnlyAChange(t *testing.T) {
	var f frames
	red, blue := frametest.Solid(4, 4, color.RGBA{R: 255, A: 255}), frametest.Solid(4, 4, color.RGBA{B: 255, A: 255})
	for i, step := range []struct {
		img  *image.RGBA
		want bool
	}{{red, true}, {red, false}, {blue, true}, {red, true}, {frametest.Solid(2, 8, color.RGBA{R: 255, A: 255}), true}} {
		if got := f.observe(step.img); got != step.want {
			t.Fatalf("frame %d: changed = %t, want %t", i, got, step.want)
		}
	}
	if f.serial != 4 {
		t.Fatalf("serial %d, want 4", f.serial)
	}
	// The last frame is a copy: a later change of the capture does not reach it.
	f.observe(red)
	red.Pix[0] = 0
	if f.last.Pix[0] != 255 {
		t.Fatal("the last frame shares the capture's pixels")
	}
}

// A different stride can show different pixels from the same byte slice.
func TestFramesTrackVisibleLayoutChanges(t *testing.T) {
	img := frametest.Solid(3, 2, color.RGBA{A: 255})
	img.Rect.Max.X = 2
	img.Pix[12] = 255
	var f frames
	f.observe(img)
	first := f.stamp()
	f.observe(img)
	if first.frame == 0 || f.stamp() != first {
		t.Fatal("a repeated capture needs the same nonzero stamp")
	}
	img.Stride = 8
	f.observe(img)
	if f.stamp() == first {
		t.Fatal("a new second row kept the old stamp")
	}
}

func TestFramesTellAnInputThatChangedNothing(t *testing.T) {
	var samples atomic.Uint64
	f := frames{samples: &samples}
	f.observe(frametest.Solid(2, 2, color.RGBA{A: 255}))
	if f.unchangedAfterInput() {
		t.Fatal("unchanged before any settled frame")
	}
	f.settled(f.stamp())
	f.inputSinceShot = true
	if !f.unchangedAfterInput() {
		t.Fatal("an input that left the settled frame counts as a change")
	}
	samples.Add(1)
	if f.unchangedAfterInput() {
		t.Fatal("a change the driver sampled between captures was missed")
	}
	f.settled(f.stamp())
	if f.unchangedAfterInput() {
		t.Fatal("unchanged without input since the settled frame")
	}
	f.inputSinceShot = true
	f.shot = frameStamp{}
	if f.unchangedAfterInput() {
		t.Fatal("unchanged against a forgotten frame")
	}
}

// screenDriver is a driver whose capture, posting time, state and frame
// count the test sets.
type screenDriver struct {
	driver.Driver
	frame  *image.RGBA
	posted time.Time
	count  atomic.Uint64
}

func (d *screenDriver) Capture(context.Context) (*image.RGBA, error) { return d.frame, nil }
func (d *screenDriver) Posted() (time.Time, bool)                    { return d.posted, !d.posted.IsZero() }
func (d *screenDriver) Inspect(context.Context) (map[string]any, error) {
	return map[string]any{"application_log": "started"}, nil
}
func (d *screenDriver) FrameCounter() *atomic.Uint64 { return &d.count }

func TestCaptureRecordsEachCaptureWithItsChange(t *testing.T) {
	d := &screenDriver{frame: frametest.Solid(2, 2, color.RGBA{R: 9, A: 255})}
	var e execution
	e.attach(d)
	for _, img := range []*image.RGBA{d.frame, d.frame, frametest.Solid(2, 2, color.RGBA{G: 9, A: 255})} {
		d.frame = img
		if _, err := e.capture(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if e.frames.serial != 2 {
		t.Fatalf("serial %d, want 2", e.frames.serial)
	}
	dir := t.TempDir()
	if err := e.recording.Write(dir, time.Time{}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The recording is in the test directory.
	timeline, err := os.ReadFile(filepath.Join(dir, "timeline.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var changed []any
	for line := range bytes.Lines(timeline) {
		var event struct {
			Kind   string         `json:"kind"`
			Detail map[string]any `json:"detail"`
		}
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		if event.Kind == "capture" {
			changed = append(changed, event.Detail["changed"])
		}
	}
	if len(changed) != 3 || changed[0] != true || changed[1] != false || changed[2] != true {
		t.Fatalf("capture events changed %v, want true, false, true", changed)
	}
	pngs, err := filepath.Glob(filepath.Join(dir, "frame-*.png"))
	if err != nil || len(pngs) != 2 {
		t.Fatalf("frames %v, error %v", pngs, err)
	}
}

func TestAttachResolvesTheOptionalInterfaces(t *testing.T) {
	d := &screenDriver{posted: time.Now()}
	var e execution
	e.attach(d)
	d.count.Add(3)
	if n, ok := e.frames.sampled(); n != 3 || !ok {
		t.Fatalf("sampled = %d, %t", n, ok)
	}
	if posted, ok := e.posted(); !ok || !posted.Equal(d.posted) {
		t.Fatalf("posted = %v, %t", posted, ok)
	}
	state, err := e.inspect(t.Context())
	if err != nil || state["application_log"] != "started" {
		t.Fatalf("inspect = %v, %v", state, err)
	}
}

// plainDriver has none of the optional interfaces.
type plainDriver struct{ driver.Driver }

func TestAttachAnswersForADriverWithoutTheOptionalInterfaces(t *testing.T) {
	var e execution
	e.attach(plainDriver{})
	if n, ok := e.frames.sampled(); n != 0 || ok {
		t.Fatalf("sampled of a driver without a count = %d, %t", n, ok)
	}
	if _, ok := e.posted(); ok {
		t.Fatal("a posting time from a driver that does not report one")
	}
	state, err := e.inspect(t.Context())
	if state != nil || err != nil {
		t.Fatalf("inspect = %v, %v", state, err)
	}
}

// BenchmarkCapture captures 1280x800 frames, each differing from the last
// and all equal: the comparison, the copy and the recording every capture
// costs.
func BenchmarkCapture(b *testing.B) {
	captures := [2]*image.RGBA{image.NewRGBA(image.Rect(0, 0, 1280, 800)), image.NewRGBA(image.Rect(0, 0, 1280, 800))}
	captures[1].Pix[len(captures[1].Pix)-1] = 1
	run := func(b *testing.B, next func(i int) *image.RGBA) {
		d := &screenDriver{}
		var e execution
		e.attach(d)
		i := 0
		for b.Loop() {
			d.frame = next(i)
			if _, err := e.capture(b.Context()); err != nil {
				b.Fatal(err)
			}
			i++
		}
	}
	b.Run("changed", func(b *testing.B) { run(b, func(i int) *image.RGBA { return captures[i%2] }) })
	b.Run("unchanged", func(b *testing.B) { run(b, func(int) *image.RGBA { return captures[0] }) })
}
