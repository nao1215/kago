//go:build linux

package linux

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"testing"
	"time"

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

// TestReusedWindowIsWatchedAgain proves each lifetime of a reused window id
// gets its own damage object, as the server destroys the old one with the old
// window: the step that follows a DestroyNotify forgets the window's state
// once the event loop has read it. The event loop only queues the destroyed
// windows, so go test -race checks that the per-window maps stay with the
// step operations.
func TestReusedWindowIsWatchedAgain(t *testing.T) {
	d := newFakeDisplay(t, nil)
	s := &session{conn: d.conn, root: 1, owner: 2, syncAtom: 9, watched: map[xproto.Window]bool{}, tracked: map[xproto.Window]bool{}, configured: map[xproto.Window]bool{5: true}, changes: make(chan struct{}, 1), eventsDone: make(chan struct{})}
	go s.events()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const lifetimes = 20
	for range lifetimes {
		if err := s.watchDamage(5); err != nil {
			t.Fatal(err)
		}
		// No wait for the event loop: the sync orders the step after it.
		d.send(t, xproto.DestroyNotifyEvent{Event: 5, Window: 5}.Bytes())
		if err := s.currentLifetimes(ctx); err != nil {
			t.Fatal(err)
		}
		if s.configured[5] || s.tracked[5] {
			t.Fatal("the destroyed window kept its state")
		}
	}
	created := d.matching(func(r fakeRequest) bool { return r.major == fakeExtensions["DAMAGE"] && r.minor == 1 }) // DamageCreate
	if len(created) != lifetimes {
		t.Fatalf("created %d damage objects for %d lifetimes of window 5", len(created), lifetimes)
	}
}

// TestClipToRegion proves a pixel survives clipping exactly when a
// rectangle of the bounding region covers it, and turns transparent otherwise.
func TestClipToRegion(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		width, height := rapid.IntRange(1, 12).Draw(t, "width"), rapid.IntRange(1, 12).Draw(t, "height")
		img := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{R: 200, G: 100, B: 50, A: 255}), image.Point{}, draw.Src)
		rectangles := rapid.SliceOfN(rapid.Custom(func(t *rapid.T) xproto.Rectangle {
			// #nosec G115 -- The drawn values are small.
			return xproto.Rectangle{X: int16(rapid.IntRange(-4, 14).Draw(t, "x")), Y: int16(rapid.IntRange(-4, 14).Draw(t, "y")), Width: uint16(rapid.IntRange(0, 8).Draw(t, "w")), Height: uint16(rapid.IntRange(0, 8).Draw(t, "h"))}
		}), 0, 4).Draw(t, "region")
		clipToRegion(img, rectangles)
		for y := range height {
			for x := range width {
				covered := false
				for _, r := range rectangles {
					covered = covered || (x >= int(r.X) && x < int(r.X)+int(r.Width) && y >= int(r.Y) && y < int(r.Y)+int(r.Height))
				}
				want := color.RGBA{}
				if covered {
					want = color.RGBA{R: 200, G: 100, B: 50, A: 255}
				}
				if got := img.RGBAAt(x, y); got != want {
					t.Fatalf("pixel (%d, %d) = %v, covered %t", x, y, got, covered)
				}
			}
		}
	})
}
