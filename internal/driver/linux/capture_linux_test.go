//go:build linux

package linux

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"github.com/jezek/xgb/xproto"
	"pgregory.net/rapid"
)

func TestVisualComponent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		value := rapid.Uint32Range(0, 255).Draw(t, "value")
		shift := rapid.IntRange(0, 3).Draw(t, "channel") * 8
		got := component(value<<shift, 255<<shift)
		if uint32(got) != value {
			t.Fatalf("%d at shift %d became %d", value, shift, got)
		}
	})
}

func TestCompositeOwnedWindows(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 4, 4))
	draw.Draw(frame, frame.Bounds(), image.NewUniform(color.RGBA{B: 255, A: 255}), image.Point{}, draw.Src)
	overlay := image.NewRGBA(image.Rect(0, 0, 3, 2))
	draw.Draw(overlay, overlay.Bounds(), image.NewUniform(color.RGBA{R: 128, A: 128}), image.Point{}, draw.Src)
	blend(frame, overlay, image.Pt(-1, 1))
	if got := frame.RGBAAt(0, 1); got != (color.RGBA{R: 128, B: 127, A: 255}) {
		t.Fatal("alpha or clipping", got)
	}
	if got := frame.RGBAAt(2, 1); got != (color.RGBA{B: 255, A: 255}) {
		t.Fatal("outside overlay changed", got)
	}
	top := image.NewRGBA(image.Rect(0, 0, 1, 1))
	top.SetRGBA(0, 0, color.RGBA{G: 255, A: 255})
	blend(frame, top, image.Pt(0, 1))
	if got := frame.RGBAAt(0, 1); got != (color.RGBA{G: 255, A: 255}) {
		t.Fatal("stack order", got)
	}
}

func TestDecodeWindowAlpha(t *testing.T) {
	setup := &xproto.SetupInfo{ImageByteOrder: xproto.ImageOrderLSBFirst, PixmapFormats: []xproto.Format{{Depth: 32, BitsPerPixel: 32, ScanlinePad: 32}}, Roots: []xproto.ScreenInfo{{AllowedDepths: []xproto.DepthInfo{{Visuals: []xproto.VisualInfo{{VisualId: 1, RedMask: 0xff0000, GreenMask: 0xff00, BlueMask: 0xff}}}}}}}
	reply := &xproto.GetImageReply{Depth: 32, Visual: 1, Data: []byte{0, 0, 128, 128}}
	frame, err := decodeImage(setup, reply, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := frame.RGBAAt(0, 0); got != (color.RGBA{R: 128, A: 128}) {
		t.Fatal(got)
	}
	reply.Data = []byte{0}
	if _, err := decodeImage(setup, reply, 1, 1); err == nil {
		t.Fatal("truncated image accepted")
	}
}

func TestBGRAPacking(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		width := rapid.IntRange(1, 32).Draw(t, "width")
		height := rapid.IntRange(1, 16).Draw(t, "height")
		padding := rapid.IntRange(0, 8).Draw(t, "padding")
		alpha := rapid.Bool().Draw(t, "alpha")
		stride := width*4 + padding
		data := rapid.SliceOfN(rapid.Byte(), stride*height, stride*height).Draw(t, "bytes")
		dst := image.NewRGBA(image.Rect(0, 0, width, height))
		copyBGRA(dst, data, stride, alpha)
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

func TestOpaqueFrame(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		pixel := color.RGBA{R: rapid.Byte().Draw(t, "r"), G: rapid.Byte().Draw(t, "g"), B: rapid.Byte().Draw(t, "b"), A: rapid.Byte().Draw(t, "a")}
		frame := image.NewRGBA(image.Rect(0, 0, 2, 1))
		frame.SetRGBA(0, 0, pixel)
		opaque(frame)
		// Premultiplied pixels over black keep their colour and become opaque.
		if got, want := frame.RGBAAt(0, 0), (color.RGBA{R: pixel.R, G: pixel.G, B: pixel.B, A: 255}); got != want {
			t.Fatalf("%v became %v, want %v", pixel, got, want)
		}
		if got := frame.RGBAAt(1, 0); got != (color.RGBA{A: 255}) {
			t.Fatalf("transparent pixel became %v", got)
		}
	})
}

func TestBorderChanged(t *testing.T) {
	borders := map[xproto.Window]uint16{}
	if borderChanged(borders, 7, 1) {
		t.Fatal("first configure of an unknown window reported a change")
	}
	if borderChanged(borders, 7, 1) {
		t.Fatal("unchanged border reported a change")
	}
	if !borderChanged(borders, 7, 0) {
		t.Fatal("removed border not reported")
	}
	if borderChanged(borders, 7, 0) {
		t.Fatal("removal reported twice")
	}
	borders[8] = 1
	if !borderChanged(borders, 8, 0) {
		t.Fatal("border recorded at creation not compared")
	}
}
