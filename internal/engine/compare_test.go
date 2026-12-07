package engine

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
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
	a := solid(8, 8, color.RGBA{R: 3, A: 255})
	b := solid(2, 2, color.RGBA{R: 3, A: 255})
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
func TestPNGIO(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.png")
	img := solid(3, 2, color.RGBA{R: 123, A: 255})
	if err := savePNG(path, img); err != nil {
		t.Fatal(err)
	}
	got, err := loadPNG(path)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Compare(img, got, nil, 0, 0)
	if err != nil || !result.Match || result.Percent != 0 {
		t.Fatal(result, err)
	}
	if err := savePNG(filepath.Join(path, "child.png"), img); err == nil {
		t.Fatal("failed I/O accepted")
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPNG(path); err == nil {
		t.Fatal("invalid PNG accepted")
	}
}

// TestDecodePNGLimits proves an approved image whose header claims more
// pixels than a frame may hold is refused before its pixels are allocated,
// and a header with truncated pixel data fails instead of decoding a partial
// image.
func TestDecodePNGLimits(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, solid(2, 2, color.RGBA{R: 9, A: 255})); err != nil {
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
	if err := png.Encode(&seed, solid(2, 2, color.RGBA{A: 255})); err != nil {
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
	c, err := Compare(a, b, [][]int{{0, 0, 2, 2}}, 0, 100)
	if err != nil || c.Percent != 100*2.0/12 {
		t.Fatalf("got %+v %v, want 2 of 12 unmasked pixels changed", c, err)
	}
	// Left of and above a mask away from the origin.
	a, b = solid(4, 4, color.RGBA{A: 255}), solid(4, 4, color.RGBA{A: 255})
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
	frame := solid(2, 2, color.RGBA{A: 255})
	for _, pair := range [][2]*image.RGBA{{nil, frame}, {frame, nil}, {nil, nil}} {
		if _, err := Compare(pair[0], pair[1], nil, 0, 0); err == nil {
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
	c, err := Compare(subA, subB, nil, 0, 0)
	if err != nil || c.Percent != 25 || c.Match {
		t.Fatalf("got %+v %v, want 1 of 4 pixels changed", c, err)
	}
	if same, err := Compare(subA, subA, nil, 0, 0); err != nil || !same.Match {
		t.Fatalf("identical sub-images: %+v %v", same, err)
	}
}
