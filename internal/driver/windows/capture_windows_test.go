//go:build windows

package windows

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"slices"
	"testing"

	win "golang.org/x/sys/windows"
	"pgregory.net/rapid"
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

// TestStretch checks stretch: the same size keeps every pixel, a uniform
// image stays uniform, and every value lies between its neighbors in src.
func TestStretch(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		w, h := rapid.IntRange(1, 12).Draw(t, "w"), rapid.IntRange(1, 12).Draw(t, "h")
		src := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := range src.Pix {
			src.Pix[i] = rapid.Byte().Draw(t, "pixel")
		}
		if got := stretch(src, src.Rect.Size()); !slices.Equal(got.Pix, src.Pix) {
			t.Fatalf("stretch to the same size changed pixels")
		}
		size := image.Pt(rapid.IntRange(1, 30).Draw(t, "to w"), rapid.IntRange(1, 30).Draw(t, "to h"))
		got := stretch(src, size)
		if got.Rect.Size() != size {
			t.Fatalf("stretch made %v, want %v", got.Rect.Size(), size)
		}
		lowest, highest := slices.Min(src.Pix), slices.Max(src.Pix)
		for _, v := range got.Pix {
			if v < lowest || v > highest {
				t.Fatalf("value %d outside the source's %d..%d", v, lowest, highest)
			}
		}
		uniform := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := range uniform.Pix {
			uniform.Pix[i] = 77
		}
		for _, v := range stretch(uniform, size).Pix {
			if v != 77 {
				t.Fatalf("uniform image stretched to %d", v)
			}
		}
	})
}

// TestWitnessedCapture proves which render of a window a capture returns:
// never one torn by PrintWindow while another is to be had.
func TestWitnessedCapture(t *testing.T) {
	paint := func(c color.RGBA, white int) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, 40, 30))
		for y := range 30 {
			for x := range 40 {
				img.SetRGBA(x, y, c)
				if y < white {
					img.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
				}
			}
		}
		return img
	}
	blue, red := color.RGBA{0, 0, 200, 255}, color.RGBA{200, 0, 0, 255}
	whole := paint(blue, 0)
	bordered := paint(blue, 0)
	for x := range 40 {
		bordered.SetRGBA(x, 0, red)
	}
	covered := paint(red, 0)
	// clock is the window with n pixels of a clock the screen has drawn on.
	clock := func(n int) *image.RGBA {
		img := paint(blue, 0)
		for x := range n {
			img.SetRGBA(x+5, 20, red)
		}
		return img
	}
	for name, test := range map[string]struct {
		renders []*image.RGBA
		screen  *image.RGBA
		want    *image.RGBA
		calls   int
	}{
		"whole":                {[]*image.RGBA{whole}, whole, whole, 1},
		"the border differs":   {[]*image.RGBA{whole}, bordered, whole, 1},
		"torn once":            {[]*image.RGBA{paint(blue, 10), whole}, bordered, whole, 2},
		"torn alike twice":     {[]*image.RGBA{paint(blue, 10), paint(blue, 10), whole}, bordered, whole, 3},
		"covered":              {[]*image.RGBA{whole, whole, whole}, covered, whole, 3},
		"torn while covered":   {[]*image.RGBA{paint(blue, 10), whole, whole, whole}, covered, whole, 4},
		"screen not readable":  {[]*image.RGBA{paint(blue, 10), whole, whole, whole}, nil, whole, 4},
		"changing all through": {[]*image.RGBA{clock(1), clock(2), clock(3), clock(4), paint(blue, 10)}, whole, clock(1), 5},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			var seen witness
			got, err := seen.witnessed(func() (*image.RGBA, error) {
				calls++
				return test.renders[calls-1], nil
			}, func() (*image.RGBA, error) {
				if test.screen == nil {
					return nil, errors.New("no screen")
				}
				return test.screen, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Pix, test.want.Pix) || calls != test.calls {
				t.Errorf("the wrong render after %d calls, want %d", calls, test.calls)
			}
		})
	}
}

// TestWitnessKnowsItsFrame proves that a capture equal to the last one
// vouched for does not read the screen, also after the caller changed that
// frame, and that a white one never passes for it.
func TestWitnessKnowsItsFrame(t *testing.T) {
	paint := func(white int) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, 20, 20))
		for i := range img.Pix {
			img.Pix[i] = 100
			if i < white*img.Stride {
				img.Pix[i] = 255
			}
		}
		return img
	}
	var seen witness
	looks := 0
	capture := func(renders ...*image.RGBA) *image.RGBA {
		t.Helper()
		got, err := seen.witnessed(func() (*image.RGBA, error) {
			next := renders[0]
			renders = renders[1:]
			return next, nil
		}, func() (*image.RGBA, error) {
			looks++
			return paint(0), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := capture(paint(0))
	first.Pix[0] = 1
	if got := capture(paint(0)); looks != 1 || !bytes.Equal(got.Pix, paint(0).Pix) {
		t.Errorf("the same frame again: %d looks at the screen, want 1", looks)
	}
	if got := capture(paint(5), paint(0)); looks != 2 || !bytes.Equal(got.Pix, paint(0).Pix) {
		t.Errorf("a white frame, then the same: %d looks at the screen, want 2", looks)
	}
}
