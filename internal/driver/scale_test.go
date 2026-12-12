package driver

import (
	"image"
	"testing"

	"pgregory.net/rapid"
)

func TestScaleUnscaledKeepsValues(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		v := rapid.IntRange(-4000, 4000).Draw(t, "v")
		for _, s := range []Scale{0, Unscaled} {
			if got := s.Length(v); v >= 0 && got != v {
				t.Fatalf("Scale(%d).Length(%d) = %d", s, v, got)
			}
			if got := s.Coordinate(v); got != v {
				t.Fatalf("Scale(%d).Coordinate(%d) = %d", s, v, got)
			}
		}
		rects := [][]int{{v, v, 3, 4}}
		if got := Unscaled.Rectangles(rects); &got[0][0] != &rects[0][0] {
			t.Fatalf("Unscaled.Rectangles copied %v", rects)
		}
	})
}

func TestScaleExamples(t *testing.T) {
	t.Parallel()
	cases := []struct {
		scale  Scale
		length int
		want   int
	}{
		{125, 1280, 1600},
		{125, 800, 1000},
		{125, 801, 1001},
		{150, 801, 1202},
		{200, 640, 1280},
	}
	for _, c := range cases {
		if got := c.scale.Length(c.length); got != c.want {
			t.Errorf("Scale(%d).Length(%d) = %d, want %d", c.scale, c.length, got, c.want)
		}
	}
	if got := Scale(200).Point(image.Pt(10, 0)); got != image.Pt(21, 1) {
		t.Errorf("Scale(200).Point(10, 0) = %v, want (21, 1)", got)
	}
	if got := Scale(125).Rectangles([][]int{{1, 1, 2, 2}}); len(got) != 1 || got[0][0] != 1 || got[0][1] != 1 || got[0][2] != 3 || got[0][3] != 3 {
		t.Errorf("Scale(125).Rectangles([1 1 2 2]) = %v, want [[1 1 3 3]]", got)
	}
	if Scale(125).Suffix() != "@125" || Unscaled.Suffix() != "" || Scale(0).Suffix() != "" {
		t.Errorf("suffixes: %q %q %q", Scale(125).Suffix(), Unscaled.Suffix(), Scale(0).Suffix())
	}
}

// TestScaleRectanglesCover checks that a scaled mask holds the device pixel
// of every logical pixel it masks, and stays within the scaled client.
func TestScaleRectanglesCover(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		s := Scale(rapid.SampledFrom([]int{100, 125, 150, 175, 200, 225, 250, 300}).Draw(t, "scale"))
		width, height := rapid.IntRange(1, 300).Draw(t, "width"), rapid.IntRange(1, 300).Draw(t, "height")
		x, y := rapid.IntRange(0, width-1).Draw(t, "x"), rapid.IntRange(0, height-1).Draw(t, "y")
		w, h := rapid.IntRange(1, width-x).Draw(t, "w"), rapid.IntRange(1, height-y).Draw(t, "h")
		r := s.Rectangles([][]int{{x, y, w, h}})[0]
		device := image.Rect(r[0], r[1], r[0]+r[2], r[1]+r[3])
		for _, p := range []image.Point{{x, y}, {x + w - 1, y + h - 1}} {
			if q := s.Point(p); !q.In(device) {
				t.Fatalf("Scale(%d): logical %v maps to %v outside %v", s, p, q, device)
			}
		}
		client := image.Rect(0, 0, s.Length(width), s.Length(height))
		// Rounding the client size can drop under a fractional edge by one pixel.
		if !device.In(client.Inset(-1)) {
			t.Fatalf("Scale(%d): mask %v leaves client %v", s, device, client)
		}
		if q := s.Point(image.Pt(width-1, height-1)); !q.In(client) {
			t.Fatalf("Scale(%d): last pixel maps to %v outside client %v", s, q, client)
		}
	})
}

// TestScaleOfDPI maps Windows' DPI steps to percents.
func TestScaleOfDPI(t *testing.T) {
	for dpi, want := range map[int]Scale{96: 100, 120: 125, 144: 150, 168: 175, 192: 200, 106: 110} {
		if got := ScaleOfDPI(dpi); got != want {
			t.Errorf("ScaleOfDPI(%d) = %d, want %d", dpi, got, want)
		}
	}
}

// TestLogical returns the smallest logical length whose device length
// covers the one given, and inverts Length.
func TestLogical(t *testing.T) {
	for _, s := range []Scale{0, 100, 110, 125, 150, 175, 200} {
		for v := 1; v <= 2100; v++ {
			got := s.Logical(v)
			if s.Length(got) < v || (got > 0 && s.Length(got-1) >= v) {
				t.Fatalf("scale %d: Logical(%d) = %d, Length gives %d", s, v, got, s.Length(got))
			}
			if back := s.Logical(s.Length(v)); back > v {
				t.Fatalf("scale %d: Logical(Length(%d)) = %d", s, v, back)
			}
		}
	}
	if got := Scale(175).Logical(1000); got != 572 {
		t.Errorf("Logical(1000) at 175%% = %d, want 572", got)
	}
}
