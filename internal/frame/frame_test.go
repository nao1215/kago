package frame

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/nao1215/kago/internal/frame/frametest"
	"pgregory.net/rapid"
)

func TestComparisonBoundaries(t *testing.T) {
	a := frametest.Solid(2000, 1, color.RGBA{A: 255})
	b := frametest.Solid(2000, 1, color.RGBA{A: 255})
	b.SetRGBA(0, 0, color.RGBA{R: 40, A: 255})
	c, err := Compare(a, b, nil, 40, 0)
	if err != nil || !c.Match {
		t.Fatalf("delta boundary: %+v %v", c, err)
	}
	b.SetRGBA(0, 0, color.RGBA{R: 41, A: 255})
	c, err = Compare(a, b, nil, 40, 0.05)
	if err != nil || !c.Match || c.Percent != 0.05 {
		t.Fatalf("share boundary: %+v %v", c, err)
	}
	b.SetRGBA(1, 0, color.RGBA{G: 41, A: 255})
	c, err = Compare(a, b, nil, 40, 0.05)
	if err != nil || c.Match {
		t.Fatalf("share exceeded: %+v %v", c, err)
	}
	diff := Difference(a, b, nil, 40)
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
		a := frametest.Solid(w, h, color.RGBA{A: 255})
		b := frametest.Solid(w, h, color.RGBA{A: 255})
		// #nosec G115 -- The generator restricts delta to 0..255.
		b.SetRGBA(x, y, color.RGBA{R: uint8(delta), A: 255})
		same, err := Compare(a, a, nil, channel, 0)
		if err != nil || same.Percent != 0 || !same.Match {
			t.Fatal("identity", same, err)
		}
		ab, err := Compare(a, b, nil, channel, 0)
		if err != nil {
			t.Fatal(err)
		}
		ba, err := Compare(b, a, nil, channel, 0)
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
		masked, err := Compare(a, b, [][]int{{x, y, 1, 1}}, channel, 0)
		if err != nil || !masked.Match || masked.Percent != 0 {
			t.Fatal("mask", masked, err)
		}
		relaxed, err := Compare(a, b, nil, 255, 100)
		if err != nil || !relaxed.Match {
			t.Fatal("threshold monotonicity")
		}
	})
}

func TestSubimagesAndMasks(t *testing.T) {
	a := frametest.Solid(8, 8, color.RGBA{R: 3, A: 255})
	b := frametest.Solid(2, 2, color.RGBA{R: 3, A: 255})
	sub, ok := a.SubImage(image.Rect(3, 3, 5, 5)).(*image.RGBA)
	if !ok {
		t.Fatal("SubImage of an RGBA is not an RGBA")
	}
	c, err := Compare(sub, b, nil, 0, 0)
	if err != nil || !c.Match || c.Percent != 0 {
		t.Fatal(c, err)
	}
	c, err = Compare(sub, b, [][]int{{0, 0, 100, 100}, {0, 0, 1, 1}}, 0, 0)
	if err != nil || !c.Match || c.Percent != 0 {
		t.Fatal(c, err)
	}
	if _, err := Compare(a, b, nil, 40, 0.05); err == nil {
		t.Fatal("size mismatch accepted")
	}
	if _, err := Compare(a, a, [][]int{{0, 0, -1, 1}}, 40, 0.05); err == nil {
		t.Fatal("invalid mask accepted")
	}
}

func TestBlank(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		width := rapid.IntRange(2, 32).Draw(t, "width")
		height := rapid.IntRange(2, 16).Draw(t, "height")
		pixel := color.RGBA{R: rapid.Byte().Draw(t, "red"), G: rapid.Byte().Draw(t, "green"), A: 255}
		parent := frametest.Solid(width+4, height+4, pixel)
		frame, ok := parent.SubImage(image.Rect(2, 2, width+2, height+2)).(*image.RGBA)
		if !ok {
			t.Fatal("SubImage of an RGBA is not an RGBA")
		}
		if !Blank(frame) {
			t.Fatal("uniform strided frame accepted")
		}
		frame.SetRGBA(2, 2, color.RGBA{B: 255, A: 255})
		if Blank(frame) {
			t.Fatal("nonuniform frame rejected")
		}
		for i := 3; i < len(parent.Pix); i += 4 {
			parent.Pix[i] = 0
		}
		if !Blank(frame) {
			t.Fatal("transparent nonuniform RGB accepted")
		}
	})
	if !Blank(nil) || !Blank(image.NewRGBA(image.Rectangle{})) {
		t.Fatal("empty frame accepted")
	}
}

// TestCompareMaskEdges counts the pixels right of and below a
// mask, which the mask must not cover.
func TestCompareMaskEdges(t *testing.T) {
	a := frametest.Solid(4, 4, color.RGBA{A: 255})
	b := frametest.Solid(4, 4, color.RGBA{A: 255})
	for _, p := range []image.Point{{0, 0}, {1, 1}, {2, 0}, {0, 2}} {
		b.SetRGBA(p.X, p.Y, color.RGBA{R: 255, A: 255})
	}
	c, err := Compare(a, b, [][]int{{0, 0, 2, 2}}, 0, 100)
	if err != nil || c.Percent != 100*2.0/12 {
		t.Fatalf("got %+v %v, want 2 of 12 unmasked pixels changed", c, err)
	}
	// Left of and above a mask away from the origin.
	a, b = frametest.Solid(4, 4, color.RGBA{A: 255}), frametest.Solid(4, 4, color.RGBA{A: 255})
	for _, p := range []image.Point{{0, 1}, {1, 0}, {2, 2}} {
		b.SetRGBA(p.X, p.Y, color.RGBA{R: 255, A: 255})
	}
	c, err = Compare(a, b, [][]int{{1, 1, 2, 2}}, 0, 100)
	if err != nil || c.Percent != 100*2.0/12 {
		t.Fatalf("offset mask: got %+v %v, want 2 of 12 unmasked pixels changed", c, err)
	}
}

// TestCompareMissingFrame rejects a nil frame on either side.
func TestCompareMissingFrame(t *testing.T) {
	frame := frametest.Solid(2, 2, color.RGBA{A: 255})
	for _, pair := range [][2]*image.RGBA{{nil, frame}, {frame, nil}, {nil, nil}} {
		if _, err := Compare(pair[0], pair[1], nil, 0, 0); err == nil {
			t.Fatalf("%v accepted", pair)
		}
	}
}

// TestCompareSubImages compares frames whose rows are not contiguous, as
// sub-images of a larger capture are, including the last row of the parent.
func TestCompareSubImages(t *testing.T) {
	a := frametest.Solid(4, 4, color.RGBA{A: 255})
	b := frametest.Solid(4, 4, color.RGBA{A: 255})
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
	c, err := Compare(subA, subB, nil, 0, 0)
	if err != nil || c.Percent != 25 || c.Match {
		t.Fatalf("got %+v %v, want 1 of 4 pixels changed", c, err)
	}
	if same, err := Compare(subA, subA, nil, 0, 0); err != nil || !same.Match {
		t.Fatalf("identical sub-images: %+v %v", same, err)
	}
}

func TestSettleComparisonAllocations(t *testing.T) {
	a, b := frametest.Padded(17, 11, 3), frametest.Padded(17, 11, 5)
	allocs := testing.AllocsPerRun(20, func() {
		changed, err := VisibleChange(a, b, nil)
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
		a, b := frametest.Padded(w, h, 1), frametest.Padded(w, h, 3)
		b.Pix[y*b.Stride+x*4+channel] ^= 1
		for _, masks := range [][][]int{nil, {{0, 0, w, h}}, {{x, y, 1, 1}}, {{w / 2, h / 2, w, h}}} {
			want, err := Compare(a, b, masks, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			got, err := VisibleChange(a, b, masks)
			if err != nil || got == want.Match {
				t.Fatalf("changed %t, error %v, reference %+v", got, err, want)
			}
		}
	})
}

func TestSettleComparisonValidatesMasksBeforePixelChanges(t *testing.T) {
	a, b := frametest.Solid(8, 8, color.RGBA{A: 255}), frametest.Solid(8, 8, color.RGBA{R: 255, A: 255})
	if _, err := VisibleChange(a, b, [][]int{{1, 1, 1, 1}, {0, 0, 0, 1}}); err == nil {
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
	a, b := frametest.Padded(17, 11, 3), frametest.Padded(17, 11, 5)
	b.Pix[17*4]++ // First byte of row padding.
	for _, masks := range [][][]int{nil, {{1, 1, 3, 4}}} {
		want := exhaustiveComparison(a, b, masks, 4, 0.5)
		allocs := testing.AllocsPerRun(20, func() {
			got, err := Compare(a, b, masks, 4, 0.5)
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
				got, err := Compare(a, b, masks, channel, 0.5)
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
			a := frametest.Solid(1280, 800, color.RGBA{B: 7, A: 255})
			cur := frametest.Solid(1280, 800, color.RGBA{B: 7, A: 255})
			if tc.change {
				cur.SetRGBA(1279, 799, color.RGBA{R: 255, A: 255})
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Compare(a, cur, tc.masks, 40, 0.05); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestDecodePNGLimits proves an approved image whose header claims more
// pixels than a frame may hold is refused before its pixels are allocated,
// and a header with truncated pixel data fails instead of decoding a partial
// image.
func TestDecodePNGLimits(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, frametest.Solid(2, 2, color.RGBA{R: 9, A: 255})); err != nil {
		t.Fatal(err)
	}
	valid := encoded.Bytes()
	// The IHDR chunk follows the 8-byte signature: length, type, width,
	// height, five more bytes, then its CRC over type and data.
	resized := func(width, height uint32) []byte {
		data := bytes.Clone(valid)
		binary.BigEndian.PutUint32(data[16:], width)
		binary.BigEndian.PutUint32(data[20:], height)
		binary.BigEndian.PutUint32(data[29:], crc32.ChecksumIEEE(data[12:29]))
		return data
	}
	if _, err := DecodePNG(bytes.NewReader(resized(2, 2))); err != nil {
		t.Fatal("the rewritten header broke a valid PNG:", err)
	}
	if _, err := DecodePNG(bytes.NewReader(resized(1<<20, 1<<20))); err == nil || err.Error() != "PNG dimensions exceed frame limit" {
		t.Fatalf("oversized PNG: %v", err)
	}
	if _, err := DecodePNG(bytes.NewReader(valid[:33])); err == nil {
		t.Fatal("PNG without pixel data accepted")
	}
}

func FuzzDecodePNG(f *testing.F) {
	var seed bytes.Buffer
	if err := png.Encode(&seed, frametest.Solid(2, 2, color.RGBA{A: 255})); err != nil {
		f.Fatal(err)
	}
	f.Add(seed.Bytes())
	f.Add([]byte("bad"))
	f.Fuzz(func(t *testing.T, data []byte) {
		img, err := DecodePNG(bytes.NewReader(data))
		if err == nil && (img == nil || img.Rect.Empty()) {
			t.Fatal("empty accepted image")
		}
	})
}
