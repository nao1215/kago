package frame

import "image"

// FromBGRA copies rows of 32-bit BGRA pixels, stride bytes apart in src,
// into dst as RGBA. With alpha the fourth byte of each pixel is kept;
// without it every pixel is opaque. The X11 and Windows captures arrive in
// this order.
func FromBGRA(dst *image.RGBA, src []byte, stride int, alpha bool) {
	for y := 0; y < dst.Rect.Dy(); y++ {
		input := src[y*stride : y*stride+dst.Rect.Dx()*4]
		output := dst.Pix[y*dst.Stride : y*dst.Stride+dst.Rect.Dx()*4]
		for i := 0; i < len(input); i += 4 {
			output[i], output[i+1], output[i+2], output[i+3] = input[i+2], input[i+1], input[i], 255
			if alpha {
				output[i+3] = input[i+3]
			}
		}
	}
}
