//go:build !darwin

package main

// paintDialog draws a second window in bg with a white marker in its
// top-left corner, so its frames are never one colour.
func paintDialog(pixels []byte, width, height, stride int, bg uint32) {
	fill(pixels, width, height, stride, 0, 0, width, height, bg)
	fill(pixels, width, height, stride, 10, 10, 40, 10, 0xffffff)
}
