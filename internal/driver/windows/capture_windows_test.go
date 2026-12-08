//go:build windows

package windows

import (
	"image"
	"slices"
	"testing"

	win "golang.org/x/sys/windows"
)

// TestCaptureLayers checks the layering of composite: the target
// at the origin, only shown windows above it that overlap it, bottom to top.
func TestCaptureLayers(t *testing.T) {
	target := appWindow{hwnd: 2, client: image.Rect(40, 40, 360, 280), shown: true}
	windows := []appWindow{
		{hwnd: 5, client: image.Rect(500, 500, 600, 600), shown: true},
		{hwnd: 4, client: image.Rect(120, 120, 200, 180), shown: false},
		{hwnd: 3, client: image.Rect(120, 120, 200, 180), shown: true},
		target,
		{hwnd: 1, client: image.Rect(40, 40, 360, 280), shown: true},
	}
	layers := stack(target, windows)
	got := make([]win.HWND, 0, len(layers))
	for _, w := range layers {
		got = append(got, w.hwnd)
	}
	if !slices.Equal(got, []win.HWND{2, 3}) {
		t.Fatalf("layers %v, want the target and the shown overlapping window above it", got)
	}
}
