//go:build linux

package wayland

import "testing"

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
