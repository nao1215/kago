package frame

import (
	"fmt"
	"image"
	"image/color"
	"testing"

	"pgregory.net/rapid"
)

func TestBGRAPacking(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		width := rapid.IntRange(1, 32).Draw(t, "width")
		height := rapid.IntRange(1, 16).Draw(t, "height")
		padding := rapid.IntRange(0, 8).Draw(t, "padding")
		alpha := rapid.Bool().Draw(t, "alpha")
		stride := width*4 + padding
		data := rapid.SliceOfN(rapid.Byte(), stride*height, stride*height).Draw(t, "bytes")
		dst := image.NewRGBA(image.Rect(0, 0, width, height))
		FromBGRA(dst, data, stride, alpha)
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				i := y*stride + x*4
				want := color.RGBA{R: data[i+2], G: data[i+1], B: data[i], A: 255}
				if alpha {
					want.A = data[i+3]
				}
				if got := dst.RGBAAt(x, y); got != want {
					t.Fatalf("pixel (%d,%d): %v want %v", x, y, got, want)
				}
			}
		}
	})
}

// BenchmarkFromBGRA converts one 1280x800 capture, opaque and keeping alpha,
// the conversion every X11 and Windows capture runs.
func BenchmarkFromBGRA(b *testing.B) {
	const width, height = 1280, 800
	src := make([]byte, width*height*4)
	for i := range src {
		src[i] = byte(i)
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	for _, alpha := range []bool{false, true} {
		b.Run(fmt.Sprintf("alpha=%t", alpha), func(b *testing.B) {
			b.SetBytes(int64(len(src)))
			for b.Loop() {
				FromBGRA(dst, src, width*4, alpha)
			}
		})
	}
}
