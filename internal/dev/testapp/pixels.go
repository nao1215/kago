package main

import "os"

// colors are the state colours, 0xRRGGBB, by state; every client of the
// test application paints a state in the same colour.
var colors = [...]uint32{0x183046, 0xd35400, 0x2980b9, 0x27ae60, 0x8e44ad, 0xf1c40f, 0x16a085, 0x34495e, 0x111111, 0xeeeeee}

// paintState draws a main window into pixels, rows of stride bytes of
// blue, green, red and an unused byte: the state colour, a label of
// state+1 white bars where the X11 client writes its state, the popup and
// the marker, or with KAGO_GRID a colour per pixel that gridColor defines.
func paintState(pixels []byte, width, height, stride int, state uint32, popup, marker bool) {
	if os.Getenv("KAGO_GRID") == "1" {
		for y := range height {
			for x := range width {
				fill(pixels, width, height, stride, x, y, 1, 1, gridColor(x, y))
			}
		}
		return
	}
	state %= uint32(len(colors))
	fill(pixels, width, height, stride, 0, 0, width, height, colors[state])
	if os.Getenv("KAGO_BLANK") != "1" {
		for i := range int(state) + 1 {
			fill(pixels, width, height, stride, 20+6*i, 20, 4, 10, 0xffffff)
		}
	}
	if popup {
		fill(pixels, width, height, stride, 80, 80, 80, 60, 0x27ae60)
	}
	if marker {
		fill(pixels, width, height, stride, width-30, height-30, 30, 30, 0xffffff)
	}
}

// paintDialog draws a second window in bg with a white marker in its
// top-left corner, so its frames are never one colour.
func paintDialog(pixels []byte, width, height, stride int, bg uint32) {
	fill(pixels, width, height, stride, 0, 0, width, height, bg)
	fill(pixels, width, height, stride, 10, 10, 40, 10, 0xffffff)
}

// fill paints the rectangle of width by height pixels at (x, y), clipped to
// the buffer, in the 0xRRGGBB colour.
func fill(pixels []byte, width, height, stride, x, y, w, h int, rgb uint32) {
	for row := max(y, 0); row < min(y+h, height); row++ {
		for col := max(x, 0); col < min(x+w, width); col++ {
			i := row*stride + col*4
			// #nosec G115 -- Each byte takes one channel of the 0xRRGGBB colour.
			pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte(rgb), byte(rgb>>8), byte(rgb>>16), 0xff
		}
	}
}

// gridColor is the colour KAGO_GRID paints at (x, y): red counts columns,
// green counts rows and blue holds the high bits of both, so every pixel of
// a window up to 4096 pixels a side differs from every other.
func gridColor(x, y int) uint32 {
	// #nosec G115 -- Each part is masked to one byte.
	return uint32(x&0xff)<<16 | uint32(y&0xff)<<8 | uint32((x>>8)&0xf|(y>>8)&0xf<<4)
}
