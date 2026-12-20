package engine

import (
	"image"
	"image/color"
	"testing"

	"pgregory.net/rapid"
)

func solid(width, height int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}
func TestComparisonBoundaries(t *testing.T) {
	a := solid(2000, 1, color.RGBA{A: 255})
	b := solid(2000, 1, color.RGBA{A: 255})
	b.SetRGBA(0, 0, color.RGBA{R: 40, A: 255})
	c, err := compare(a, b, nil, 40, 0)
	if err != nil || !c.Match {
		t.Fatalf("delta boundary: %+v %v", c, err)
	}
	b.SetRGBA(0, 0, color.RGBA{R: 41, A: 255})
	c, err = compare(a, b, nil, 40, 0.05)
	if err != nil || !c.Match || c.Percent != 0.05 {
		t.Fatalf("share boundary: %+v %v", c, err)
	}
	b.SetRGBA(1, 0, color.RGBA{G: 41, A: 255})
	c, err = compare(a, b, nil, 40, 0.05)
	if err != nil || c.Match {
		t.Fatalf("share exceeded: %+v %v", c, err)
	}
	diff := difference(a, b, nil, 40)
	if diff.RGBAAt(0, 0) != (color.RGBA{R: 255, B: 255, A: 255}) {
		t.Fatal("missing magenta diff")
	}
}
func TestComparisonProperties(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		w := rapid.IntRange(1, 20).Draw(t, "width")
		h := rapid.IntRange(1, 20).Draw(t, "height")
		channel := rapid.IntRange(0, 255).Draw(t, "channel")
		x := rapid.IntRange(0, w-1).Draw(t, "x")
		y := rapid.IntRange(0, h-1).Draw(t, "y")
		delta := rapid.IntRange(0, 255).Draw(t, "delta")
		a := solid(w, h, color.RGBA{A: 255})
		b := solid(w, h, color.RGBA{A: 255})
		// #nosec G115 -- The generator restricts delta to 0..255.
		b.SetRGBA(x, y, color.RGBA{R: uint8(delta), A: 255})
		same, err := compare(a, a, nil, channel, 0)
		if err != nil || same.Percent != 0 || !same.Match {
			t.Fatal("identity", same, err)
		}
		ab, err := compare(a, b, nil, channel, 0)
		if err != nil {
			t.Fatal(err)
		}
		ba, err := compare(b, a, nil, channel, 0)
		if err != nil || ab != ba {
			t.Fatal("symmetry", ab, ba, err)
		}
		want := 0.0
		if delta > channel {
			want = 100 / float64(w*h)
		}
		if ab.Percent != want {
			t.Fatalf("delta %d threshold %d: %+v", delta, channel, ab)
		}
		masked, err := compare(a, b, [][]int{{x, y, 1, 1}}, channel, 0)
		if err != nil || !masked.Match || masked.Percent != 0 {
			t.Fatal("mask", masked, err)
		}
		relaxed, err := compare(a, b, nil, 255, 100)
		if err != nil || !relaxed.Match {
			t.Fatal("threshold monotonicity")
		}
	})
}
func TestSubimagesAndMasks(t *testing.T) {
	a := solid(8, 8, color.RGBA{R: 3, A: 255})
	b := solid(2, 2, color.RGBA{R: 3, A: 255})
	sub, ok := a.SubImage(image.Rect(3, 3, 5, 5)).(*image.RGBA)
	if !ok {
		t.Fatal("SubImage of an RGBA is not an RGBA")
	}
	c, err := compare(sub, b, nil, 0, 0)
	if err != nil || !c.Match || c.Percent != 0 {
		t.Fatal(c, err)
	}
	c, err = compare(sub, b, [][]int{{0, 0, 100, 100}, {0, 0, 1, 1}}, 0, 0)
	if err != nil || !c.Match || c.Percent != 0 {
		t.Fatal(c, err)
	}
	if _, err := compare(a, b, nil, 40, 0.05); err == nil {
		t.Fatal("size mismatch accepted")
	}
	if _, err := compare(a, a, [][]int{{0, 0, -1, 1}}, 40, 0.05); err == nil {
		t.Fatal("invalid mask accepted")
	}
}

func TestBlankFrame(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		width := rapid.IntRange(2, 32).Draw(t, "width")
		height := rapid.IntRange(2, 16).Draw(t, "height")
		pixel := color.RGBA{R: rapid.Byte().Draw(t, "red"), G: rapid.Byte().Draw(t, "green"), A: 255}
		parent := solid(width+4, height+4, pixel)
		frame, ok := parent.SubImage(image.Rect(2, 2, width+2, height+2)).(*image.RGBA)
		if !ok {
			t.Fatal("SubImage of an RGBA is not an RGBA")
		}
		if !BlankFrame(frame) {
			t.Fatal("uniform strided frame accepted")
		}
		frame.SetRGBA(2, 2, color.RGBA{B: 255, A: 255})
		if BlankFrame(frame) {
			t.Fatal("nonuniform frame rejected")
		}
		for i := 3; i < len(parent.Pix); i += 4 {
			parent.Pix[i] = 0
		}
		if !BlankFrame(frame) {
			t.Fatal("transparent nonuniform RGB accepted")
		}
	})
	if !BlankFrame(nil) || !BlankFrame(image.NewRGBA(image.Rectangle{})) {
		t.Fatal("empty frame accepted")
	}
}

func TestPercentPair(t *testing.T) {
	for _, tc := range []struct {
		changed, limit float64
		want           string
	}{
		{98.811198, 0.05, "98.81 0.05"},
		{3, 0.1, "3 0.1"},
		{0.5, 0.001, "0.5 0.001"},
		{0.004, 0, "0.004 0"},
		{0.0000004, 0, "0.0000004 0"},
		{99.999, 50, "99.999 50"},
		{100, 0.05, "100 0.05"},
		{0.0501, 0.05, "0.0501 0.05"},
		{0.051, 0.05, "0.051 0.05"},
		{1.004, 1, "1.004 1"},
	} {
		changed, limit := percentPair(tc.changed, tc.limit)
		if got := changed + " " + limit; got != tc.want {
			t.Fatalf("%v %v: got %q want %q", tc.changed, tc.limit, got, tc.want)
		}
	}
}

func TestPercentPairProperties(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		changed := rapid.Float64Range(0, 100).Draw(t, "changed")
		limit := rapid.Float64Range(0, 100).Draw(t, "limit")
		c, l := percentPair(changed, limit)
		if changed > 0 && c == "0" || limit > 0 && l == "0" {
			t.Fatalf("non-zero printed as 0: %q %q", c, l)
		}
		if changed < 100 && c == "100" {
			t.Fatalf("%v printed as 100", changed)
		}
		if changed != limit && c == l && changed-limit > 1e-9 {
			t.Fatalf("%v and %v both read %q", changed, limit, c)
		}
	})
}

// TestPercentPrecision pins the decimals chosen at 0 and 100, which need no
// extra digits, and next to them, which do.
func TestPercentPrecision(t *testing.T) {
	for v, want := range map[float64]int{0: 2, 100: 2, 0.001: 3, 99.999: 3, 50: 2} {
		if got := percentPrecision(v); got != want {
			t.Errorf("percentPrecision(%v) = %d, want %d", v, got, want)
		}
	}
}

// TestCompareMaskEdges counts the pixels right of and below a
// mask, which the mask must not cover.
func TestCompareMaskEdges(t *testing.T) {
	a := solid(4, 4, color.RGBA{A: 255})
	b := solid(4, 4, color.RGBA{A: 255})
	for _, p := range []image.Point{{0, 0}, {1, 1}, {2, 0}, {0, 2}} {
		b.SetRGBA(p.X, p.Y, color.RGBA{R: 255, A: 255})
	}
	c, err := compare(a, b, [][]int{{0, 0, 2, 2}}, 0, 100)
	if err != nil || c.Percent != 100*2.0/12 {
		t.Fatalf("got %+v %v, want 2 of 12 unmasked pixels changed", c, err)
	}
	// Left of and above a mask away from the origin.
	a, b = solid(4, 4, color.RGBA{A: 255}), solid(4, 4, color.RGBA{A: 255})
	for _, p := range []image.Point{{0, 1}, {1, 0}, {2, 2}} {
		b.SetRGBA(p.X, p.Y, color.RGBA{R: 255, A: 255})
	}
	c, err = compare(a, b, [][]int{{1, 1, 2, 2}}, 0, 100)
	if err != nil || c.Percent != 100*2.0/12 {
		t.Fatalf("offset mask: got %+v %v, want 2 of 12 unmasked pixels changed", c, err)
	}
}

// TestCompareMissingFrame rejects a nil frame on either side.
func TestCompareMissingFrame(t *testing.T) {
	frame := solid(2, 2, color.RGBA{A: 255})
	for _, pair := range [][2]*image.RGBA{{nil, frame}, {frame, nil}, {nil, nil}} {
		if _, err := compare(pair[0], pair[1], nil, 0, 0); err == nil {
			t.Fatalf("%v accepted", pair)
		}
	}
}

// TestCompareSubImages compares frames whose rows are not contiguous, as
// sub-images of a larger capture are, including the last row of the parent.
func TestCompareSubImages(t *testing.T) {
	a := solid(4, 4, color.RGBA{A: 255})
	b := solid(4, 4, color.RGBA{A: 255})
	b.SetRGBA(0, 0, color.RGBA{R: 255, A: 255}) // outside the sub-image
	b.SetRGBA(2, 3, color.RGBA{R: 255, A: 255})
	rect := image.Rect(1, 2, 3, 4)
	subA, ok := a.SubImage(rect).(*image.RGBA)
	if !ok {
		t.Fatal("sub-image is not RGBA")
	}
	subB, ok := b.SubImage(rect).(*image.RGBA)
	if !ok {
		t.Fatal("sub-image is not RGBA")
	}
	c, err := compare(subA, subB, nil, 0, 0)
	if err != nil || c.Percent != 25 || c.Match {
		t.Fatalf("got %+v %v, want 1 of 4 pixels changed", c, err)
	}
	if same, err := compare(subA, subA, nil, 0, 0); err != nil || !same.Match {
		t.Fatalf("identical sub-images: %+v %v", same, err)
	}
}

// paddedFrame returns a translated subimage with green padding around its rows.
func paddedFrame(w, h, pad int) *image.RGBA {
	parent := solid(w+2*pad, h+2, color.RGBA{G: 255, A: 255})
	parent.Rect = parent.Rect.Add(image.Pt(-2*pad, pad))
	rect := image.Rect(-pad, pad+2, w-pad, h+pad+2)
	sub, ok := parent.SubImage(rect).(*image.RGBA)
	if !ok {
		panic("RGBA subimage changed type")
	}
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			sub.SetRGBA(x, y, color.RGBA{B: 1, A: 255})
		}
	}
	return sub
}

func TestSettleComparisonAllocations(t *testing.T) {
	a, b := paddedFrame(17, 11, 3), paddedFrame(17, 11, 5)
	allocs := testing.AllocsPerRun(20, func() {
		changed, err := visibleChange(a, b, nil)
		if err != nil || changed {
			t.Fatal(changed, err)
		}
	})
	if allocs != 0 {
		t.Fatalf("equal padded frames allocated %g times", allocs)
	}
}

func TestSettleComparisonProperties(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		w := rapid.IntRange(1, 32).Draw(t, "width")
		h := rapid.IntRange(1, 32).Draw(t, "height")
		x := rapid.IntRange(0, w-1).Draw(t, "x")
		y := rapid.IntRange(0, h-1).Draw(t, "y")
		channel := rapid.IntRange(0, 3).Draw(t, "changed channel")
		a, b := paddedFrame(w, h, 1), paddedFrame(w, h, 3)
		b.Pix[y*b.Stride+x*4+channel] ^= 1
		for _, masks := range [][][]int{nil, {{0, 0, w, h}}, {{x, y, 1, 1}}, {{w / 2, h / 2, w, h}}} {
			want, err := compare(a, b, masks, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			got, err := visibleChange(a, b, masks)
			if err != nil || got == want.Match {
				t.Fatalf("changed %t, error %v, reference %+v", got, err, want)
			}
		}
	})
}

func TestSettleComparisonValidatesMasksBeforePixelChanges(t *testing.T) {
	a, b := painted(color.RGBA{A: 255}), painted(color.RGBA{R: 255, A: 255})
	if _, err := visibleChange(a, b, [][]int{{1, 1, 1, 1}, {0, 0, 0, 1}}); err == nil {
		t.Fatal("first pixel difference hid invalid mask")
	}
}

// exhaustiveComparison counts every unmasked RGB difference in frame coordinates.
func exhaustiveComparison(a, b *image.RGBA, masks [][]int, channel int, limit float64) Comparison {
	var count, total int
	for y := range a.Rect.Dy() {
		for x := range a.Rect.Dx() {
			if masked(x, y, masks) {
				continue
			}
			total++
			p := a.RGBAAt(a.Rect.Min.X+x, a.Rect.Min.Y+y)
			q := b.RGBAAt(b.Rect.Min.X+x, b.Rect.Min.Y+y)
			if changed([]byte{p.R, p.G, p.B}, []byte{q.R, q.G, q.B}, channel) {
				count++
			}
		}
	}
	var percent float64
	if total > 0 {
		percent = 100 * float64(count) / float64(total)
	}
	return Comparison{Percent: percent, Match: percent <= limit}
}

func TestCompareEqualVisibleRows(t *testing.T) {
	a, b := paddedFrame(17, 11, 3), paddedFrame(17, 11, 5)
	b.Pix[17*4]++ // First byte of row padding.
	for _, masks := range [][][]int{nil, {{1, 1, 3, 4}}} {
		want := exhaustiveComparison(a, b, masks, 4, 0.5)
		allocs := testing.AllocsPerRun(20, func() {
			got, err := compare(a, b, masks, 4, 0.5)
			if err != nil || got != want {
				t.Fatalf("compare = %+v, %v, want %+v", got, err, want)
			}
		})
		if allocs != 0 {
			t.Errorf("equal visible rows with %v masks allocated %g times", masks, allocs)
		}
	}
	for _, channel := range []int{0, 3, 4, 255} {
		for i := range 4 {
			idx := (b.Rect.Dy()-1)*b.Stride + (b.Rect.Dx()-1)*4 + i
			b.Pix[idx] ^= 4
			for _, masks := range [][][]int{nil, {{0, 0, 16, 11}}, {{16, 10, 1, 1}}, {{0, 0, 17, 11}}} {
				got, err := compare(a, b, masks, channel, 0.5)
				if want := exhaustiveComparison(a, b, masks, channel, 0.5); err != nil || got != want {
					t.Fatalf("channel %d, masks %v, compare = %+v, %v, want %+v", channel, masks, got, err, want)
				}
			}
			b.Pix[idx] ^= 4
		}
	}
}

func BenchmarkScreenshotComparison(b *testing.B) {
	for _, tc := range []struct {
		name   string
		masks  [][]int
		change bool
	}{
		{"equal", nil, false},
		{"masked-equal", [][]int{{20, 30, 12, 12}}, false},
		{"last-pixel", nil, true},
		{"masked-last-pixel", [][]int{{20, 30, 12, 12}}, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			a := solid(1280, 800, color.RGBA{B: 7, A: 255})
			cur := solid(1280, 800, color.RGBA{B: 7, A: 255})
			if tc.change {
				cur.SetRGBA(1279, 799, color.RGBA{R: 255, A: 255})
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := compare(a, cur, tc.masks, 40, 0.05); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
