//go:build darwin

package macos

import (
	"context"
	"image/color"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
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
	const corner = 20
	differing := 0
	for y := range copied.Rect.Dy() {
		for x := range copied.Rect.Dx() {
			if (x < corner || x >= copied.Rect.Dx()-corner) && (y < corner || y >= copied.Rect.Dy()-corner) {
				continue
			}
			if copied.RGBAAt(x, y) != captured.RGBAAt(x, y) {
				differing++
			}
		}
	}
	if differing > 0 {
		t.Fatalf("%d pixels differ between screencapture and the window server's copy", differing)
	}
}

// TestClientTicks runs the test client without kago for 1.5 s, then for
// 1.5 s while its window is copied every 20 ms as the sampling does, and
// reports the late ticks of each phase: it tells a client that stalls by
// itself from one that stalls while its window is copied.
func TestClientTicks(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Skip("KAGO_TESTAPP names no test application; make e2e-macos sets it")
	}
	if err := loadSystem(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	log := process.NewLog()
	child, err := process.Start(ctx, app, nil, os.Environ(), "", log)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, _, err := child.Stop(); err != nil {
			t.Error(err)
		}
	}()
	<-time.After(1500 * time.Millisecond)
	alone := strings.Count(log.String(), " late")
	windows := systemWindows([]int{child.PID()}, true)
	copies, failures := 0, 0
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for end := time.After(1500 * time.Millisecond); ; {
		select {
		case <-end:
			copied := strings.Count(log.String(), " late") - alone
			t.Errorf("experiment: %d late ticks alone, %d while %d copies of %d windows were taken (%d failed): %s", alone, copied, copies, len(windows), failures, log.String())
			return
		case <-tick.C:
			for _, w := range windows {
				copies++
				if withWindowImage(w.id, func(copiedImage, []byte) {}) != nil {
					failures++
				}
			}
		}
	}
}
