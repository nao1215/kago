//go:build darwin

package macos

import "testing"

// TestDisplayPixels takes the backing scales macOS uses and refuses a
// fractional one, which kago cannot convert points to.
func TestDisplayPixels(t *testing.T) {
	for _, c := range []struct {
		scale float64
		want  int
		ok    bool
	}{{1, 1, true}, {2, 2, true}, {1.5, 0, false}, {0, 0, false}} {
		got, err := display{W: 1440, H: 900, Scale: c.scale}.pixels()
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("scale %g: %d, %v", c.scale, got, err)
		}
	}
}

// TestImageOptions asks for every backing pixel at 2 and for one pixel a
// point at 1, on any display.
func TestImageOptions(t *testing.T) {
	if got := imageOptions(1); got != ignoreFraming|nominalResolution {
		t.Errorf("1x: %#x", got)
	}
	if got := imageOptions(2); got != ignoreFraming|bestResolution {
		t.Errorf("2x: %#x", got)
	}
}
