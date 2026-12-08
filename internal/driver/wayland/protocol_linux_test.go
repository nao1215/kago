//go:build linux

package wayland

import (
	"image/color"
	"testing"
)

// XRGB8888 is stored little endian as B, G, R, X; the image is opaque RGBA,
// and stride padding is skipped.
func TestToRGBA_SwapsChannelsAndSkipsPadding(t *testing.T) {
	stride := 12
	pixels := make([]byte, stride*2)
	copy(pixels[0:], []byte{1, 2, 3, 0, 4, 5, 6, 0})
	copy(pixels[stride:], []byte{7, 8, 9, 0, 10, 11, 12, 0})
	img := toRGBA(pixels, 2, 2, stride, false)
	if got := img.RGBAAt(1, 0); got != (color.RGBA{R: 6, G: 5, B: 4, A: 255}) {
		t.Fatalf("pixel (1,0) = %v", got)
	}
	flipped := toRGBA(pixels, 2, 2, stride, true)
	if got := flipped.RGBAAt(0, 0); got != (color.RGBA{R: 9, G: 8, B: 7, A: 255}) {
		t.Fatalf("flipped pixel (0,0) = %v", got)
	}
}
