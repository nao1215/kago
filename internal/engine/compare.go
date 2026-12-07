package engine

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/spec"
)

// Comparison records the changed share of unmasked pixels.
type Comparison struct {
	// Percent is the share of unmasked pixels over the channel threshold.
	Percent float64
	// Match indicates that the percentage is within tolerance.
	Match bool
}

// maxDecimals covers the exact decimal expansion of any float64.
const maxDecimals = 1100

// percentText renders v with at most p decimals and no trailing zeros.
func percentText(v float64, p int) string {
	s := strconv.FormatFloat(v, 'f', p, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
	}
	return s
}

// percentPrecision is the fewest decimals, at least two, that keep a non-zero
// v from reading 0 and a v below 100 from reading 100.
func percentPrecision(v float64) int {
	p := 2
	for p < maxDecimals && (v > 0 && percentText(v, p) == "0" || v < 100 && percentText(v, p) == "100") {
		p++
	}
	return p
}

// percentPair renders the changed share and its limit compactly; when the two
// differ but would read alike, both get more decimals until they do not.
func percentPair(changed, limit float64) (string, string) {
	pc, pl := percentPrecision(changed), percentPrecision(limit)
	for changed != limit && percentText(changed, pc) == percentText(limit, pl) && pc < maxDecimals {
		pc++
		pl++
	}
	return percentText(changed, pc), percentText(limit, pl)
}

func packed(img *image.RGBA) []byte {
	if img.Stride == img.Rect.Dx()*4 && len(img.Pix) == img.Rect.Dx()*img.Rect.Dy()*4 {
		return img.Pix
	}
	buf := make([]byte, 0, img.Rect.Dx()*img.Rect.Dy()*4)
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		i := img.PixOffset(img.Rect.Min.X, y)
		buf = append(buf, img.Pix[i:i+img.Rect.Dx()*4]...)
	}
	return buf
}

// Compare compares RGB channels, excluding masks, without encoding images.
func Compare(old, cur *image.RGBA, masks [][]int, channel int, maxPercent float64) (Comparison, error) {
	if old == nil || cur == nil {
		return Comparison{}, fmt.Errorf("missing frame for comparison")
	}
	if old.Rect.Size() != cur.Rect.Size() {
		return Comparison{}, fmt.Errorf("baseline size %dx%d differs from captured size %dx%d", old.Rect.Dx(), old.Rect.Dy(), cur.Rect.Dx(), cur.Rect.Dy())
	}
	if old.Rect.Empty() {
		return Comparison{}, fmt.Errorf("empty frame")
	}
	if err := spec.CheckComparison(channel, maxPercent, masks); err != nil {
		return Comparison{}, err
	}
	if len(masks) == 0 && sha256.Sum256(packed(old)) == sha256.Sum256(packed(cur)) {
		return Comparison{Match: true}, nil
	}
	total, count := 0, 0
	eachChanged(old, cur, masks, channel, func(_, _ int, changed bool) {
		total++
		if changed {
			count++
		}
	})
	result := Comparison{}
	if total > 0 {
		result.Percent = 100 * float64(count) / float64(total)
	}
	result.Match = result.Percent <= maxPercent
	return result, nil
}

// eachChanged visits every unmasked pixel of two equally sized frames and reports
// whether any RGB channel differs by more than channel.
func eachChanged(old, cur *image.RGBA, masks [][]int, channel int, visit func(x, y int, changed bool)) {
	a, b := packed(old), packed(cur)
	width, height := cur.Rect.Dx(), cur.Rect.Dy()
	for y := range height {
		for x := range width {
			if masked(x, y, masks) {
				continue
			}
			i := (y*width + x) * 4
			visit(x, y, changed(a[i:i+3], b[i:i+3], channel))
		}
	}
}

func masked(x, y int, masks [][]int) bool {
	for _, r := range masks {
		if x >= r[0] && y >= r[1] && x-r[0] < r[2] && y-r[1] < r[3] {
			return true
		}
	}
	return false
}
func changed(a, b []byte, threshold int) bool {
	for i := range 3 {
		delta := int(a[i]) - int(b[i])
		if delta > threshold || delta < -threshold {
			return true
		}
	}
	return false
}
func difference(old, cur *image.RGBA, masks [][]int, channel int) *image.RGBA {
	diff := image.NewRGBA(image.Rect(0, 0, cur.Rect.Dx(), cur.Rect.Dy()))
	draw.Draw(diff, diff.Bounds(), cur, cur.Rect.Min, draw.Src)
	if old.Rect.Size() != cur.Rect.Size() {
		draw.Draw(diff, diff.Bounds(), image.NewUniform(color.RGBA{R: 255, B: 255, A: 255}), image.Point{}, draw.Src)
		return diff
	}
	eachChanged(old, cur, masks, channel, func(x, y int, changed bool) {
		if changed {
			diff.SetRGBA(x, y, color.RGBA{R: 255, B: 255, A: 255})
		}
	})
	return diff
}

// DecodePNG checks dimensions before allocating a decoded frame.
func DecodePNG(r io.ReadSeeker) (*image.RGBA, error) {
	config, err := png.DecodeConfig(r)
	if err != nil {
		return nil, err
	}
	if driver.CheckSize(config.Width, config.Height) != nil {
		return nil, fmt.Errorf("PNG dimensions exceed frame limit")
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	decoded, err := png.Decode(r)
	if err != nil {
		return nil, err
	}
	img := image.NewRGBA(decoded.Bounds())
	draw.Draw(img, img.Bounds(), decoded, decoded.Bounds().Min, draw.Src)
	return img, nil
}
func loadPNG(path string) (_ *image.RGBA, err error) {
	// #nosec G304 -- The caller supplies a local spec, baseline or artifact path to this file operation.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return DecodePNG(f)
}
func savePNG(path string, img *image.RGBA) error {
	return writeFile(path, func(w io.Writer) error { return png.Encode(w, img) })
}

// BlankFrame reports empty, uniform or entirely transparent pixels before masking.
func BlankFrame(img *image.RGBA) bool {
	if img == nil || img.Rect.Empty() {
		return true
	}
	first := img.RGBAAt(img.Rect.Min.X, img.Rect.Min.Y)
	uniform, transparent := true, true
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
			pixel := img.RGBAAt(x, y)
			uniform = uniform && pixel == first
			transparent = transparent && pixel.A == 0
			if !uniform && !transparent {
				return false
			}
		}
	}
	return true
}
