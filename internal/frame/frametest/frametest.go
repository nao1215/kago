// Package frametest builds frames for tests of the packages that compare,
// record or report them.
package frametest

import (
	"image"
	"image/color"
)

// Solid returns a width by height frame filled with c.
func Solid(width, height int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return img
}

// Padded returns a width by height sub-image of a larger translated frame,
// so its rows are not contiguous and its bounds do not start at the origin.
// The visible pixels are {B: 1, A: 255}; the padding around them is green.
func Padded(width, height, pad int) *image.RGBA {
	parent := Solid(width+2*pad, height+2, color.RGBA{G: 255, A: 255})
	parent.Rect = parent.Rect.Add(image.Pt(-2*pad, pad))
	rect := image.Rect(-pad, pad+2, width-pad, height+pad+2)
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
