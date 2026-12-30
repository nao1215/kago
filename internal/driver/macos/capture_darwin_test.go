//go:build darwin

package macos

import (
	"context"
	"image"
	"image/color"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
)

func TestRGBAConvertsEachAlphaLayout(t *testing.T) {
	// One pixel, blue 0x40, green 0x80, red 0xff, alpha 0x80, then row padding.
	data := []byte{0x40, 0x80, 0xff, 0x80, 0, 0, 0, 0}
	for _, tc := range []struct {
		alpha uint32
		want  color.RGBA
	}{
		{alphaPremultipliedFirst, color.RGBA{R: 0xff, G: 0x80, B: 0x40, A: 0x80}},
		{alphaFirst, color.RGBA{R: 0x80, G: 0x40, B: 0x20, A: 0x80}},
		{alphaNoneSkipFirst, color.RGBA{R: 0xff, G: 0x80, B: 0x40, A: 0xff}},
	} {
		c := copiedImage{W: 1, H: 1, Stride: 8, Bits: 32, Info: byteOrder32Little | tc.alpha}
		img, err := c.rgba(data)
		if err != nil {
			t.Fatal(err)
		}
		if got := img.RGBAAt(0, 0); got != tc.want {
			t.Errorf("alpha layout %d: %v, want %v", tc.alpha, got, tc.want)
		}
	}
}

func TestRGBARejectsShortOrUnknownCopies(t *testing.T) {
	short := copiedImage{W: 2, H: 2, Stride: 8, Bits: 32, Info: byteOrder32Little | alphaFirst}
	if _, err := short.rgba(make([]byte, 15)); err == nil {
		t.Error("a copy shorter than its rows was accepted")
	}
	bigEndian := copiedImage{W: 1, H: 1, Stride: 4, Bits: 32, Info: alphaFirst}
	if _, err := bigEndian.rgba(make([]byte, 4)); err == nil {
		t.Error("an unknown byte order was accepted")
	}
}

// TestScreencaptureMatchesTheCopy checks the fallback of a system without
// CGWindowListCreateImage on one that has it: screencapture captures the
// same pixels as the window server's copy, apart from the rounded corners.
func TestScreencaptureMatchesTheCopy(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Skip("KAGO_TESTAPP names no test application; make e2e-macos sets it")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	d, err := New(ctx, 320, 240)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := d.(*session)
	if !ok {
		t.Fatalf("New returned %T", d)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := s.Launch(ctx, driver.App{Command: app, Env: map[string]string{"KAGO_GRID": "1"}}); err != nil {
		t.Fatal(err)
	}
	copied, err := s.Capture(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.slowCapture.Store(true)
	captured, err := s.Capture(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if captured.Rect != copied.Rect {
		t.Fatalf("screencapture gave %v, the copy %v", captured.Rect, copied.Rect)
	}
	// The window's rounded corners differ between the two: screencapture
	// draws what lies behind them. macOS 26 rounds them more than macOS 15,
	// out to 24 pixels from the bottom corners of a 320x240 window.
	const corner = 32
	var differing []image.Point
	for y := range copied.Rect.Dy() {
		for x := range copied.Rect.Dx() {
			if (x < corner || x >= copied.Rect.Dx()-corner) && (y < corner || y >= copied.Rect.Dy()-corner) {
				continue
			}
			if copied.RGBAAt(x, y) != captured.RGBAAt(x, y) {
				differing = append(differing, image.Pt(x, y))
			}
		}
	}
	if len(differing) > 0 {
		t.Fatalf("%d pixels of the %v image differ between screencapture and the window server's copy, first %v", len(differing), copied.Rect.Size(), differing[:min(len(differing), 20)])
	}
}

func TestSamplerCountsALongGapAsAChange(t *testing.T) {
	start := time.Unix(0, 0)
	var seen sampler
	steps := []struct {
		name  string
		sum   uint64
		after time.Duration
		gap   time.Duration
		want  bool
	}{
		{"first sample", 1, 0, sampleGap, true},
		{"same sum soon after", 1, 20 * time.Millisecond, sampleGap, false},
		{"same sum at the gap", 1, 70 * time.Millisecond, sampleGap, false},
		{"same sum after a longer gap", 1, 130 * time.Millisecond, sampleGap, true},
		{"new sum", 2, 150 * time.Millisecond, sampleGap, true},
		{"slow capture checks sums alone", 2, time.Second, 0, false},
	}
	for _, step := range steps {
		if got := seen.changed(step.sum, start.Add(step.after), step.gap); got != step.want {
			t.Errorf("%s: changed = %t, want %t", step.name, got, step.want)
		}
	}
}

func TestCapturedStackKeepsTheCapturedWindowAndThoseAboveIt(t *testing.T) {
	// Frontmost first: a menu over the main window, a palette beside it,
	// the main window, and a window below it.
	shown := []appWindow{
		{id: 4, shown: true, frame: image.Rect(50, 50, 90, 90)},
		{id: 3, shown: true, frame: image.Rect(500, 0, 600, 100)},
		{id: 2, shown: true, frame: image.Rect(0, 0, 320, 268)},
		{id: 1, shown: true, frame: image.Rect(10, 10, 100, 100)},
	}
	ids := func(windows []appWindow) []uint32 {
		var out []uint32
		for _, w := range windows {
			out = append(out, w.id)
		}
		return out
	}
	if got := ids(capturedStack(shown, 2)); !slices.Equal(got, []uint32{2, 4}) {
		t.Errorf("stack of the main window = %v, want [2 4]", got)
	}
	if got := ids(capturedStack(shown, 9)); !slices.Equal(got, []uint32{4, 3, 2, 1}) {
		t.Errorf("stack of a window not shown = %v, want every window", got)
	}
}

// BenchmarkCopiedImageRGBA converts one 1280x800 window server copy, opaque
// and with straight alpha, the conversion every macOS capture runs.
func BenchmarkCopiedImageRGBA(b *testing.B) {
	const width, height = 1280, 800
	data := make([]byte, width*height*4)
	for i := range data {
		data[i] = byte(i)
	}
	for _, c := range []struct {
		name  string
		alpha uint32
	}{{"opaque", alphaNoneSkipFirst}, {"straight", alphaFirst}} {
		copied := copiedImage{W: width, H: height, Stride: width * 4, Bits: 32, Info: byteOrder32Little | c.alpha}
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(len(data)))
			for b.Loop() {
				if _, err := copied.rgba(data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
