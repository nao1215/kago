// Package frame holds the pixel work on captured and approved frames: the
// comparison of two frames with its channel threshold, tolerance and masks,
// the rules those values follow, the difference image, the blank and the
// visible-change checks, and decoding an approved PNG.
package frame

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"

	"github.com/nao1215/kago/internal/gui"
)

// Comparison records the changed share of unmasked pixels.
type Comparison struct {
	// Percent is the share of unmasked pixels over the channel threshold.
	Percent float64
	// Match indicates that the percentage is within tolerance.
	Match bool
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

// Compare compares the RGB channels of two frames, excluding masks, without
// encoding them, and reports the share of unmasked pixels whose channels
// differ by more than channel and whether it is within maxPercent.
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
	if err := CheckComparison(channel, maxPercent, masks); err != nil {
		return Comparison{}, err
	}
	if equalPixels(old, cur) {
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

// equalPixels compares the visible RGBA bytes of equally sized frames.
func equalPixels(a, b *image.RGBA) bool {
	width := a.Rect.Dx() * 4
	for y := range a.Rect.Dy() {
		if !bytes.Equal(a.Pix[y*a.Stride:][:width], b.Pix[y*b.Stride:][:width]) {
			return false
		}
	}
	return true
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

// Difference returns cur with every unmasked pixel that differs from old by
// more than channel painted magenta, or all magenta when the sizes differ.
func Difference(old, cur *image.RGBA, masks [][]int, channel int) *image.RGBA {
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

// Blank reports empty, uniform or entirely transparent pixels before masking.
func Blank(img *image.RGBA) bool {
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

// VisibleChange reports a resize or an unmasked RGB difference between captures.
func VisibleChange(old, cur *image.RGBA, masks [][]int) (bool, error) {
	if old.Rect.Size() != cur.Rect.Size() {
		return true, nil
	}
	if old.Rect.Empty() {
		return false, fmt.Errorf("empty frame")
	}
	if err := CheckComparison(0, 0, masks); err != nil {
		return false, err
	}
	width := cur.Rect.Dx() * 4
	for y := range cur.Rect.Dy() {
		a := old.Pix[y*old.Stride:][:width]
		b := cur.Pix[y*cur.Stride:][:width]
		if bytes.Equal(a, b) {
			continue
		}
		for i := 0; i < width; i += 4 {
			if !bytes.Equal(a[i:i+3], b[i:i+3]) && !masked(i/4, y, masks) {
				return true, nil
			}
		}
	}
	return false, nil
}

// CheckComparison rejects a channel delta, percentage or mask a spec could not
// hold, with the messages decoding reports for them.
func CheckComparison(channel int, percent float64, masks [][]int) error {
	return errors.Join(CheckChannel(channel), CheckPercent(percent), checkMasks(masks))
}

// CheckChannel rejects a channel delta outside 0..255.
func CheckChannel(channel int) error {
	if channel < 0 || channel > 255 {
		return fmt.Errorf("must be in 0..255")
	}
	return nil
}

// CheckPercent rejects a percentage outside 0..100.
func CheckPercent(percent float64) error {
	if !(percent >= 0 && percent <= 100) {
		return fmt.Errorf("must be in 0..100")
	}
	return nil
}

// ErrMask rejects a mask rectangle that cannot hold.
var ErrMask = errors.New("mask requires nonnegative x,y and positive width,height")

// checkMasks rejects a mask that is not four numbers, a nonnegative x and y
// and a positive width and height, with ErrMask.
func checkMasks(masks [][]int) error {
	for _, r := range masks {
		if len(r) != 4 || r[0] < 0 || r[1] < 0 || r[2] <= 0 || r[3] <= 0 {
			return ErrMask
		}
	}
	return nil
}

// DecodePNG checks dimensions before allocating a decoded frame.
func DecodePNG(r io.ReadSeeker) (*image.RGBA, error) {
	config, err := png.DecodeConfig(r)
	if err != nil {
		return nil, err
	}
	if gui.CheckSize(config.Width, config.Height) != nil {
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
