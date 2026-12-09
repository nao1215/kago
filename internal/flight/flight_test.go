package flight

import (
	"bufio"
	"encoding/json"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func solid(c color.RGBA, w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return img
}

func TestRecorderKeepsAFrameOnlyWhenItChanged(t *testing.T) {
	r := New()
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

func TestRecorderDropsTheOldestFramesPastItsBound(t *testing.T) {
	r := New()
	side := 1024
	for i := range 30 {
		r.keep(solid(color.RGBA{R: uint8(i), A: 255}, side, side))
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
	r := New()
	for i := range maxEvents + 10 {
		r.Note("n", map[string]any{"i": i})
	}
	if len(r.events) != maxEvents || r.events[0].Detail["i"] != 10 {
		t.Fatalf("kept %d events from %v", len(r.events), r.events[0].Detail)
	}
}

func TestWriteKeepsTheWindowFromItsStart(t *testing.T) {
	r := New()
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
