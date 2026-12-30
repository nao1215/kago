//go:build linux

package linux

import (
	"context"
	"encoding/binary"
	"fmt"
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

// TestDecodeImageFormats proves every 24- and 32-bit ZPixmap layout an X
// server may report, in either byte order, with either channel order, any
// scanline pad and an alpha channel at depth 32, decodes to the pixels it
// encodes: the general path agrees with the BGRA fast path.
func TestDecodeImageFormats(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		bits := rapid.SampledFrom([]byte{24, 32}).Draw(t, "bpp")
		padBits := rapid.SampledFrom([]byte{8, 16, 32}).Draw(t, "pad")
		bpp, pad := int(bits), int(padBits)
		little := rapid.Bool().Draw(t, "little")
		masks := rapid.SampledFrom([][3]uint32{{0xff0000, 0xff00, 0xff}, {0xff, 0xff00, 0xff0000}}).Draw(t, "masks")
		depth := byte(24)
		if bits == 32 && rapid.Bool().Draw(t, "alpha") {
			depth = 32
		}
		width := rapid.IntRange(1, 9).Draw(t, "width")
		height := rapid.IntRange(1, 5).Draw(t, "height")
		order := byte(xproto.ImageOrderMSBFirst)
		if little {
			order = xproto.ImageOrderLSBFirst
		}
		setup := &xproto.SetupInfo{ImageByteOrder: order, PixmapFormats: []xproto.Format{{Depth: 1, BitsPerPixel: 1, ScanlinePad: 32}, {Depth: depth, BitsPerPixel: bits, ScanlinePad: padBits}}, Roots: []xproto.ScreenInfo{{AllowedDepths: []xproto.DepthInfo{{Visuals: []xproto.VisualInfo{{VisualId: 1}, {VisualId: 2, RedMask: masks[0], GreenMask: masks[1], BlueMask: masks[2]}}}}}}}
		stride := (width*bpp + pad - 1) / pad * (pad / 8)
		data := make([]byte, stride*height)
		want := make([]color.RGBA, width*height)
		for i := range want {
			c := color.RGBA{R: rapid.Byte().Draw(t, "r"), G: rapid.Byte().Draw(t, "g"), B: rapid.Byte().Draw(t, "b"), A: 255}
			pixel := uint32(c.R)*(masks[0]&-masks[0]) | uint32(c.G)*(masks[1]&-masks[1]) | uint32(c.B)*(masks[2]&-masks[2])
			if depth == 32 {
				c.A = rapid.Byte().Draw(t, "a")
				pixel |= uint32(c.A) << 24
			}
			want[i] = c
			offset := i/width*stride + i%width*bpp/8
			var encoded [4]byte
			if little {
				binary.LittleEndian.PutUint32(encoded[:], pixel)
				copy(data[offset:], encoded[:bpp/8])
			} else {
				binary.BigEndian.PutUint32(encoded[:], pixel)
				copy(data[offset:], encoded[4-bpp/8:])
			}
		}
		frame, err := decodeImage(setup, &xproto.GetImageReply{Depth: depth, Visual: 2, Data: data}, width, height)
		if err != nil {
			t.Fatal(err)
		}
		for i, c := range want {
			if got := frame.RGBAAt(i%width, i/width); got != c {
				t.Fatalf("pixel %d: %v, want %v", i, got, c)
			}
		}
	})
}

// TestDecodeImageRejects proves a pixel format, visual or image size kago
// cannot read fails the capture with an error instead of a wrong frame.
func TestDecodeImageRejects(t *testing.T) {
	setup := func(bpp, pad byte, red uint32) *xproto.SetupInfo {
		return &xproto.SetupInfo{PixmapFormats: []xproto.Format{{Depth: 24, BitsPerPixel: bpp, ScanlinePad: pad}}, Roots: []xproto.ScreenInfo{{AllowedDepths: []xproto.DepthInfo{{Visuals: []xproto.VisualInfo{{VisualId: 1, RedMask: red, GreenMask: 0xff00, BlueMask: 0xff}}}}}}}
	}
	for name, test := range map[string]struct {
		setup *xproto.SetupInfo
		reply xproto.GetImageReply
		want  string
	}{
		"16-bit pixels":    {setup(16, 32, 0xff0000), xproto.GetImageReply{Depth: 24, Visual: 1, Data: make([]byte, 4)}, "unsupported X11 pixel format 16/32"},
		"no scanline pad":  {setup(32, 0, 0xff0000), xproto.GetImageReply{Depth: 24, Visual: 1, Data: make([]byte, 4)}, "unsupported X11 pixel format 32/0"},
		"unlisted depth":   {setup(32, 32, 0xff0000), xproto.GetImageReply{Depth: 16, Visual: 1, Data: make([]byte, 4)}, "unsupported X11 pixel format 0/0"},
		"unknown visual":   {setup(32, 32, 0xff0000), xproto.GetImageReply{Depth: 24, Visual: 9, Data: make([]byte, 4)}, "unsupported X11 visual"},
		"no red channel":   {setup(32, 32, 0), xproto.GetImageReply{Depth: 24, Visual: 1, Data: make([]byte, 4)}, "unsupported X11 visual"},
		"short 24-bit row": {setup(24, 32, 0xff0000), xproto.GetImageReply{Depth: 24, Visual: 1, Data: make([]byte, 3)}, "short X11 image"},
	} {
		if _, err := decodeImage(test.setup, &test.reply, 1, 1); err == nil || err.Error() != test.want {
			t.Errorf("%s: %v, want %q", name, err, test.want)
		}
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
	s := &session{conn: d.conn, root: 1, owner: 2, atoms: atomTable{sync: 9}, windows: windowSets{watched: map[xproto.Window]bool{}, tracked: map[xproto.Window]bool{}}, sel: selection{sized: map[xproto.Window]bool{5: true}}, loop: eventLoop{changes: make(chan struct{}, 1), done: make(chan struct{})}}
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
		if s.sel.sized[5] || s.windows.tracked[5] {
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

// TestDestroyedWindowLosesItsIdentity proves a destroyed subject, selected
// client or input recipient is forgotten once the event loop read its
// DestroyNotify, so a window that reuses its id is identified again through
// the subject filters instead of being taken for the old one. A window that
// lives on keeps its role.
func TestDestroyedWindowLosesItsIdentity(t *testing.T) {
	d := newFakeDisplay(t, nil)
	s := &session{conn: d.conn, root: 1, owner: 2, atoms: atomTable{sync: 9}, windows: windowSets{watched: map[xproto.Window]bool{}, tracked: map[xproto.Window]bool{}}, loop: eventLoop{changes: make(chan struct{}, 1), done: make(chan struct{})}}
	go s.events()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.sel.subject, s.sel.window, s.sel.explicit, s.lastInput.recipient = 5, 7, true, 8
	d.send(t, xproto.DestroyNotifyEvent{Event: 1, Window: 7}.Bytes())
	d.send(t, xproto.DestroyNotifyEvent{Event: 1, Window: 8}.Bytes())
	if err := s.currentLifetimes(ctx); err != nil {
		t.Fatal(err)
	}
	if s.sel.subject != 5 || s.sel.window != 0 || s.sel.explicit || s.lastInput.recipient != 0 {
		t.Fatalf("subject %d window %d explicit %t recipient %d after the selected client and the recipient were destroyed", s.sel.subject, s.sel.window, s.sel.explicit, s.lastInput.recipient)
	}
	s.sel.window, s.lastInput.recipient = 5, 5
	d.send(t, xproto.DestroyNotifyEvent{Event: 1, Window: 5}.Bytes())
	if err := s.currentLifetimes(ctx); err != nil {
		t.Fatal(err)
	}
	if s.sel.subject != 0 || s.sel.window != 0 || s.lastInput.recipient != 0 {
		t.Fatalf("subject %d window %d recipient %d after the subject was destroyed", s.sel.subject, s.sel.window, s.lastInput.recipient)
	}
}

// BenchmarkCopyBGRA converts one 1280x800 capture, opaque and keeping alpha,
// the conversion every X11 capture runs.
func BenchmarkCopyBGRA(b *testing.B) {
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
				copyBGRA(dst, src, width*4, alpha)
			}
		})
	}
}
