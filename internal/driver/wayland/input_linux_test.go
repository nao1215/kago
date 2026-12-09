//go:build linux

package wayland

import (
	"image"
	"testing"
)

func TestClip(t *testing.T) {
	bounds := rect{Width: 100, Height: 50}
	for _, tc := range []struct{ in, want rect }{
		{rect{X: 10, Y: 10, Width: 20, Height: 20}, rect{X: 10, Y: 10, Width: 20, Height: 20}},
		{rect{X: 90, Y: 40, Width: 20, Height: 20}, rect{X: 90, Y: 40, Width: 10, Height: 10}},
		{rect{X: -5, Y: -5, Width: 10, Height: 10}, rect{X: 0, Y: 0, Width: 5, Height: 5}},
	} {
		if got := clip(tc.in, bounds); got != tc.want {
			t.Errorf("clip(%+v) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
	if got := clip(rect{X: 200, Y: 0, Width: 10, Height: 10}, bounds); got.Width > 0 {
		t.Errorf("a window outside the output clipped to %+v", got)
	}
}

// entry picks a neighbour inside the client area, the left one first.
func TestEntry(t *testing.T) {
	client := rect{X: 100, Y: 50, Width: 4, Height: 3}
	for _, tc := range []struct {
		x, y int
		want image.Point
	}{
		{2, 1, image.Pt(1, 1)},
		{0, 1, image.Pt(1, 1)},
		{3, 2, image.Pt(2, 2)},
	} {
		if got, ok := entry(client, tc.x, tc.y); !ok || got != tc.want {
			t.Errorf("entry(%d, %d) = %v, %t, want %v", tc.x, tc.y, got, ok, tc.want)
		}
	}
	if got, ok := entry(rect{Width: 1, Height: 2}, 0, 0); !ok || got != image.Pt(0, 1) {
		t.Errorf("entry in a 1x2 area = %v, %t, want (0,1)", got, ok)
	}
	if _, ok := entry(rect{Width: 1, Height: 1}, 0, 0); ok {
		t.Error("entry found a neighbour in a one-pixel area")
	}
}
