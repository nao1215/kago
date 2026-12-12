package driver

import (
	"fmt"
	"image"
)

// Scale is the display scale in percent: at 100 a logical pixel is one
// device pixel, at 125 it is 1.25 device pixels on each axis. Specs give
// logical pixels; captures hold device pixels, so a display at another
// scale gets approved images of its own.
type Scale int

// Unscaled is the scale at which logical and device pixels coincide.
const Unscaled Scale = 100

// Or returns s, or Unscaled for the zero value.
func (s Scale) Or() Scale {
	if s <= 0 {
		return Unscaled
	}
	return s
}

// baseDPI is the DPI of a display at 100%.
const baseDPI = 96

// ScaleOfDPI returns the scale of a display at dpi, rounded to the nearest
// percent; Windows reports the DPI of a scale in steps of 25%.
func ScaleOfDPI(dpi int) Scale {
	return Scale((dpi*100 + baseDPI/2) / baseDPI)
}

// Logical converts a length in device pixels back to the smallest logical
// length whose Length covers it, for messages that ask for a logical size
// at least that large: at 175%, 1000 device pixels need 572, since 571
// gives 999.
func (s Scale) Logical(v int) int {
	n := v * 100 / int(s.Or())
	for s.Length(n) < v {
		n++
	}
	for n > 0 && s.Length(n-1) >= v {
		n--
	}
	return n
}

// Length converts a logical length to device pixels, rounded to the nearest.
func (s Scale) Length(v int) int {
	return (v*int(s.Or()) + 50) / 100
}

// Coordinate converts a logical coordinate to the device pixel that holds
// the center of the logical pixel.
func (s Scale) Coordinate(v int) int {
	return floorDiv((2*v+1)*int(s.Or()), 200)
}

// Point converts a logical point as Coordinate does.
func (s Scale) Point(p image.Point) image.Point {
	return image.Pt(s.Coordinate(p.X), s.Coordinate(p.Y))
}

// Rectangles converts logical [x, y, width, height] rectangles to the
// device rectangles that cover them. Unscaled returns them as they are.
func (s Scale) Rectangles(rects [][]int) [][]int {
	if s.Or() == Unscaled || rects == nil {
		return rects
	}
	out := make([][]int, len(rects))
	for i, r := range rects {
		if len(r) != 4 {
			out[i] = r
			continue
		}
		x, y := floorDiv(r[0]*int(s), 100), floorDiv(r[1]*int(s), 100)
		right, bottom := ceilDiv((r[0]+r[2])*int(s), 100), ceilDiv((r[1]+r[3])*int(s), 100)
		out[i] = []int{x, y, right - x, bottom - y}
	}
	return out
}

// Suffix names the scale in the directory of approved images: empty at
// Unscaled, so images approved before scales existed keep their place.
func (s Scale) Suffix() string {
	if s.Or() == Unscaled {
		return ""
	}
	return fmt.Sprintf("@%d", int(s))
}

// floorDiv divides rounding toward negative infinity; d is positive.
func floorDiv(n, d int) int {
	q := n / d
	if n%d != 0 && n < 0 {
		q--
	}
	return q
}

// ceilDiv divides rounding toward positive infinity; d is positive.
func ceilDiv(n, d int) int {
	return -floorDiv(-n, d)
}
