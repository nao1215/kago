package flight

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"
)

func solid(c color.RGBA, w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return img
}

func TestRecorderKeepsAFrameOnlyWhenItChanged(t *testing.T) {
	r := New(nil)
	red, blue := solid(color.RGBA{R: 255, A: 255}, 4, 4), solid(color.RGBA{B: 255, A: 255}, 4, 4)
	for i, step := range []struct {
		img  *image.RGBA
		want bool
	}{{red, true}, {red, false}, {blue, true}, {red, true}, {solid(color.RGBA{R: 255, A: 255}, 2, 8), true}} {
		if got := r.keep(step.img); got != step.want {
			t.Fatalf("frame %d: kept = %t, want %t", i, got, step.want)
		}
	}
	// The kept frame is a copy: a later change of the capture does not reach it.
	red.Pix[0] = 0
	if r.frames[0].img.Pix[0] != 255 {
		t.Fatal("the kept frame shares the capture's pixels")
	}
}

// A different stride can show different pixels from the same byte slice.
func TestFrameIDTracksVisibleLayoutChanges(t *testing.T) {
	img := solid(color.RGBA{A: 255}, 3, 2)
	img.Rect.Max.X = 2
	img.Pix[12] = 255
	r := New(nil)
	r.keep(img)
	first := r.FrameID()
	r.keep(img)
	if first == 0 || r.FrameID() != first {
		t.Fatal("a repeated capture needs the same nonzero ID")
	}
	img.Stride = 8
	r.keep(img)
	if r.FrameID() == first {
		t.Fatal("a new second row kept the old frame ID")
	}
}

func TestRecorderDropsTheOldestFramesPastItsBound(t *testing.T) {
	r := New(nil)
	side := 1024
	var oldest weak.Pointer[image.RGBA]
	for i := range 30 {
		r.keep(solid(color.RGBA{R: uint8(i), A: 255}, side, side))
		if i == 0 {
			oldest = weak.Make(r.frames[0].img)
			if err := r.Write(t.TempDir(), r.start); err != nil {
				t.Fatal(err)
			}
		}
	}
	runtime.GC()
	if oldest.Value() != nil {
		t.Error("recorder retains the raw pixels of the evicted first frame")
	}
	if r.frameBytes > maxFrameBytes {
		t.Fatalf("kept %d bytes, bound %d", r.frameBytes, maxFrameBytes)
	}
	if last := r.frames[len(r.frames)-1].img.Pix[0]; last != 29 {
		t.Fatalf("the last frame kept is %d, want 29", last)
	}
	if first := r.frames[0].img.Pix[0]; first == 0 {
		t.Fatal("the oldest frame was kept past the bound")
	}
}

func TestRecorderDropsTheOldestEventsPastItsBound(t *testing.T) {
	r := New(nil)
	for i := range maxEvents + 10 {
		r.Note("n", map[string]any{"i": i})
	}
	if len(r.events) != maxEvents || r.events[0].Detail["i"] != 10 {
		t.Fatalf("kept %d events from %v", len(r.events), r.events[0].Detail)
	}
}

func TestWriteKeepsTheWindowFromItsStart(t *testing.T) {
	r := New(nil)
	r.Note("before", nil)
	r.keep(solid(color.RGBA{R: 255, A: 255}, 4, 4))
	from := time.Now()
	r.Event("sample", map[string]any{"ms": 12.5})
	r.keep(solid(color.RGBA{G: 255, A: 255}, 4, 4))
	r.Note("after", map[string]any{"step": 2})
	dir := filepath.Join(t.TempDir(), "flight")
	if err := r.Write(dir, from); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The file is inside the test's directory.
	f, err := os.Open(filepath.Join(dir, "timeline.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	var kinds []string
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		var e Event
		if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, e.Source+" "+e.Kind)
	}
	if got := strings.Join(kinds, ", "); got != "driver sample, engine after" {
		t.Fatalf("timeline: %s", got)
	}
	// The red frame was on screen at from; the green one came after it.
	frames, err := filepath.Glob(filepath.Join(dir, "frame-*.png"))
	if err != nil || len(frames) != 2 {
		t.Fatalf("frames %v, %v", frames, err)
	}
	// #nosec G304 -- The file is inside the test's directory.
	page, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	shown, sample, after := strings.Index(string(page), filepath.Base(frames[0])), strings.Index(string(page), "sample"), strings.Index(string(page), filepath.Base(frames[1]))
	if shown < 0 || shown > sample || sample > after {
		t.Fatalf("index.html does not list the frame shown, the sample and the next frame in order:\n%s", page)
	}
}

// png.Encode gets one buffer for each encode, including identical outputs.
type encodeCount struct {
	n   int
	rec *Recorder
	t   *testing.T
}

func (c *encodeCount) Get() *png.EncoderBuffer {
	c.n++
	if !c.rec.mu.TryLock() {
		c.t.Fatal("encoding holds the recorder lock")
	}
	c.rec.mu.Unlock()
	return nil
}

func (*encodeCount) Put(*png.EncoderBuffer) {}

func TestOverlappingRecordingsReusePNG(t *testing.T) {
	r := New(nil)
	count := &encodeCount{rec: r, t: t}
	r.pngs.encoder.BufferPool = count
	red, green, blue := color.RGBA{R: 255, A: 255}, color.RGBA{G: 255, A: 255}, color.RGBA{B: 255, A: 255}
	r.keep(solid(red, 4, 4))
	r.Note("first input", nil)
	r.keep(solid(green, 4, 4))
	first := t.TempDir()
	if err := r.Write(first, r.start); err != nil {
		t.Fatal(err)
	}
	from := time.Now()
	r.Note("second input", nil)
	r.keep(solid(blue, 4, 4))
	second := t.TempDir()
	if err := r.Write(second, from); err != nil {
		t.Fatal(err)
	}
	checkWindowPNGs(t, first, "first input", red, green)
	checkWindowPNGs(t, second, "second input", green, blue)
	if count.n != 3 {
		t.Fatalf("two overlapping windows encoded %d frames, want 3", count.n)
	}
}

func checkWindowPNGs(t *testing.T, dir, event string, colors ...color.RGBA) {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, "frame-*.png"))
	if err != nil || len(names) != len(colors) {
		t.Fatalf("frame files %v, error %v", names, err)
	}
	// #nosec G304 -- The recording is in the test directory.
	page, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	last := -1
	for i, path := range names {
		name := filepath.Base(path)
		if !strings.HasPrefix(name, fmt.Sprintf("frame-%03d-", i+1)) {
			t.Fatalf("unexpected local frame name %q", name)
		}
		at := bytes.Index(page, []byte(`src="`+name+`"`))
		if at <= last {
			t.Fatalf("missing or out-of-order frame %s", name)
		}
		if i == 1 {
			input := bytes.Index(page, []byte(event))
			if input <= last || input >= at {
				t.Fatalf("%q should appear between the frames", event)
			}
		}
		last = at
		// #nosec G304 -- The recording is in the test directory.
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds() != image.Rect(0, 0, 4, 4) {
			t.Fatal(img.Bounds())
		}
		for y := range 4 {
			for x := range 4 {
				if img.At(x, y) != colors[i] {
					t.Fatalf("%s pixel (%d,%d) differs from %v", name, x, y, colors[i])
				}
			}
		}
	}
}

func TestRecordingCacheByteLimit(t *testing.T) {
	a, b := solid(color.RGBA{A: 255}, 4, 4), solid(color.RGBA{A: 254}, 4, 4)
	size := func(img *image.RGBA) int {
		t.Helper()
		var encoded bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&encoded, img); err != nil {
			t.Fatal(err)
		}
		return encoded.Len()
	}
	small := solid(color.RGBA{A: 255, R: 254}, 4, 4)
	limit := max(size(a), size(small))
	if size(b) <= limit {
		t.Fatal("oversized fixture fits the cache")
	}
	for _, tc := range []struct {
		name        string
		second      *image.RGBA
		afterRepeat int
	}{
		{"evict", small, 2},
		{"oversized", b, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New(nil)
			count := &encodeCount{rec: r, t: t}
			r.pngs.encoder.BufferPool = count
			r.pngs.limit = limit
			r.keep(a)
			write := func(from time.Time, wantEncodes int) {
				t.Helper()
				if err := r.Write(t.TempDir(), from); err != nil {
					t.Fatal(err)
				}
				if count.n != wantEncodes {
					t.Fatalf("encoded %d times, want %d", count.n, wantEncodes)
				}
			}
			write(r.start, 1)
			write(r.start, 1)
			r.keep(tc.second)
			onlySecond := r.frames[1].at.Add(time.Nanosecond)
			write(onlySecond, 2)
			write(onlySecond, tc.afterRepeat)
			// When the second frame fits, both encode again. Otherwise only
			// the oversized second frame needs encoding.
			write(r.start, 4)
		})
	}
}

func TestFrameEvidenceDoesNotWaitForEventDelivery(t *testing.T) {
	r := New(nil)
	img := solid(color.RGBA{A: 255}, 2, 2)
	r.keep(img)
	r.mu.Lock()
	defer r.mu.Unlock()
	done := make(chan uint64, 1)
	go func() {
		r.keep(img)
		done <- r.FrameID()
	}()
	select {
	case id := <-done:
		if id != 1 {
			t.Fatalf("frame ID %d, want 1", id)
		}
	case <-time.After(time.Second):
		t.Error("recording stale-frame evidence blocked on the event log")
	}
}

// BenchmarkKeep records 1280x800 frames, each differing from the last and all
// equal, the comparison and copy every driver capture costs the recorder.
func BenchmarkKeep(b *testing.B) {
	frames := [2]*image.RGBA{image.NewRGBA(image.Rect(0, 0, 1280, 800)), image.NewRGBA(image.Rect(0, 0, 1280, 800))}
	frames[1].Pix[len(frames[1].Pix)-1] = 1
	b.Run("changed", func(b *testing.B) {
		r := New(nil)
		i := 0
		for b.Loop() {
			r.keep(frames[i%2])
			i++
		}
	})
	b.Run("unchanged", func(b *testing.B) {
		r := New(nil)
		r.keep(frames[0])
		for b.Loop() {
			r.keep(frames[0])
		}
	})
}
