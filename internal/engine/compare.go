package engine

import (
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"os"
	"path/filepath"
)

const maxFramePixels = 32_000_000

// Comparison records changed pixels after masking.
type Comparison struct {
	// Changed counts unmasked pixels over the channel threshold.
	Changed int
	// Total counts unmasked pixels.
	Total int
	// Percent is Changed as a percentage of Total.
	Percent float64
	// Match indicates that the percentage is within tolerance.
	Match bool
	// Exact indicates equal raw pixels without a per-pixel comparison.
	Exact bool
}

func thresholds(base, override Threshold) (int, float64) {
	channel, percent := 40, 0.05
	for _, t := range []Threshold{base, override} {
		if t.Channel != nil {
			channel = *t.Channel
		}
		if t.Percent != nil {
			percent = *t.Percent
		}
	}
	return channel, percent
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
	if err := validateThreshold(Threshold{Channel: &channel, Percent: &maxPercent}); err != nil {
		return Comparison{}, err
	}
	if err := validateShot(Shot{Name: "comparison", Masks: masks}); err != nil {
		return Comparison{}, err
	}
	result := Comparison{Match: true}
	a, b := packed(old), packed(cur)
	if len(masks) == 0 && sha256.Sum256(a) == sha256.Sum256(b) {
		result.Exact = true
		result.Total = cur.Rect.Dx() * cur.Rect.Dy()
		return result, nil
	}
	width, height := cur.Rect.Dx(), cur.Rect.Dy()
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if masked(x, y, masks) {
				continue
			}
			result.Total++
			i := (y*width + x) * 4
			if changed(a[i:i+3], b[i:i+3], channel) {
				result.Changed++
			}
		}
	}
	if result.Total > 0 {
		result.Percent = 100 * float64(result.Changed) / float64(result.Total)
	}
	result.Match = result.Percent <= maxPercent
	return result, nil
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
	a, b := packed(old), packed(cur)
	for y := 0; y < diff.Rect.Dy(); y++ {
		for x := 0; x < diff.Rect.Dx(); x++ {
			i := (y*diff.Rect.Dx() + x) * 4
			if !masked(x, y, masks) && changed(a[i:i+3], b[i:i+3], channel) {
				diff.SetRGBA(x, y, color.RGBA{R: 255, B: 255, A: 255})
			}
		}
	}
	return diff
}

// DecodePNG checks dimensions before allocating a decoded frame.
func DecodePNG(r io.ReadSeeker) (*image.RGBA, error) {
	config, err := png.DecodeConfig(r)
	if err != nil {
		return nil, err
	}
	if config.Width < 1 || config.Height < 1 || config.Width > 8192 || config.Height > 8192 || int64(config.Width)*int64(config.Height) > maxFramePixels {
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
func loadPNG(path string) (*image.RGBA, error) {
	// #nosec G304 -- The caller supplies a local spec, baseline or artifact path to this file operation.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return DecodePNG(f)
}
func savePNG(path string, img *image.RGBA) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".kago-*.png")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = png.Encode(f, img)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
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
