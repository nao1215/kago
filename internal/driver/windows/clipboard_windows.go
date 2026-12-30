//go:build windows

package windows

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/internal/kit"
	win "golang.org/x/sys/windows"
)

// Clipboard formats and the layouts of their data.
const (
	formatUnicodeText = 13
	formatFiles       = 15
	formatBitmapV5    = 17

	dropFilesSize    = 20 // sizeof(DROPFILES)
	bitmapV5Size     = 124
	bitmapBitFields  = 3
	bitmapColorSRGB  = 0x73524742 // LCS_sRGB
	bitmapIntent     = 4          // LCS_GM_IMAGES
	globalMoveable   = 0x0002
	clipboardRetry   = 10 * time.Millisecond
	clipboardPNGName = "PNG"
)

// clip is one format of the clipboard: a format number, or the name of one
// that programs register.
type clip struct {
	format uint32
	name   string
	data   []byte
}

// clips are the formats Windows programs put on the clipboard for c: a
// browser's for a picture, Explorer's for files.
func clips(c driver.Clipboard) ([]clip, error) {
	switch {
	case c.PNG != nil:
		picture, err := png.Decode(bytes.NewReader(c.PNG))
		if err != nil {
			return nil, err
		}
		return []clip{{name: clipboardPNGName, data: c.PNG}, {format: formatBitmapV5, data: bitmapV5(picture)}}, nil
	case len(c.Files) > 0:
		return []clip{{format: formatFiles, data: dropFiles(c.Files)}}, nil
	default:
		// Windows text has CR LF line ends.
		text := strings.ReplaceAll(strings.ReplaceAll(c.Text, "\r\n", "\n"), "\n", "\r\n")
		return []clip{{format: formatUnicodeText, data: utf16Bytes(text + "\x00")}}, nil
	}
}

func utf16Bytes(text string) []byte {
	var b []byte
	for _, unit := range utf16.Encode([]rune(text)) {
		b = binary.LittleEndian.AppendUint16(b, unit)
	}
	return b
}

// dropFiles is a DROPFILES structure with its list of wide paths, which ends
// with an empty one.
func dropFiles(paths []string) []byte {
	b := binary.LittleEndian.AppendUint32(nil, dropFilesSize)
	b = append(b, make([]byte, 12)...) // The point and whether it is outside the client area.
	b = binary.LittleEndian.AppendUint32(b, 1)
	for _, path := range paths {
		b = append(b, utf16Bytes(path+"\x00")...)
	}
	return append(b, 0, 0)
}

// bitmapV5 is a 32-bit bitmap with alpha, the bottom row first. Windows makes
// the older bitmap formats from it for a program that asks for them.
func bitmapV5(picture image.Image) []byte {
	bounds := picture.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	b := make([]byte, 0, bitmapV5Size+4*width*height)
	// #nosec G115 -- The engine bounds the picture's sides.
	for _, v := range []uint32{bitmapV5Size, uint32(width), uint32(height), 1 | 32<<16, bitmapBitFields, uint32(4 * width * height), 0, 0, 0, 0, 0x00ff0000, 0x0000ff00, 0x000000ff, 0xff000000, bitmapColorSRGB} {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	b = append(b, make([]byte, 48)...) // The end points and gamma, unused with sRGB.
	b = binary.LittleEndian.AppendUint32(b, bitmapIntent)
	b = append(b, make([]byte, 12)...) // No profile.
	for y := bounds.Max.Y - 1; y >= bounds.Min.Y; y-- {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			p, ok := color.NRGBAModel.Convert(picture.At(x, y)).(color.NRGBA)
			if ok {
				b = append(b, p.B, p.G, p.R, p.A)
			}
		}
	}
	return b
}

// SetClipboard puts c on the clipboard of the desktop kago runs on.
func (s *session) SetClipboard(ctx context.Context, c driver.Clipboard) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		all, err := clips(c)
		if err != nil {
			return fmt.Errorf("clipboard: %w", err)
		}
		if err := s.input.do(ctx, func() error { return setClips(ctx, all) }); err != nil {
			return fmt.Errorf("clipboard: %w", err)
		}
		return nil
	})
}

// setClips replaces what the clipboard holds. Only the thread that opened it
// may do so, and only one program has it open at a time. It is opened for no
// window: a window that owned it would have to answer the next program that
// copies, and this thread reads no messages.
func setClips(ctx context.Context, all []clip) (err error) {
	// A step given up on must not replace what the next one copies.
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := kit.Poll(ctx, clipboardRetry, func() (bool, error) {
		return value(procOpenClipboard, 0) != 0, nil
	}, func(err error) error { return fmt.Errorf("another program keeps it open: %w", err) }); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, check(procCloseClipboard)) }()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := check(procEmptyClipboard); err != nil {
		return err
	}
	for _, c := range all {
		if err := setClip(c); err != nil {
			return err
		}
	}
	return nil
}

func setClip(c clip) error {
	format := uintptr(c.format)
	if c.name != "" {
		name, err := win.UTF16PtrFromString(c.name)
		if err != nil {
			return err
		}
		// #nosec G103 -- The call reads the memory before it returns.
		if format = value(procRegisterClipboardFormatW, uintptr(unsafe.Pointer(name))); format == 0 {
			return fmt.Errorf("the format %s cannot be registered", c.name)
		}
	}
	memory, err := call(procGlobalAlloc, globalMoveable, uintptr(len(c.data)))
	if memory == 0 {
		return err
	}
	at, err := call(procGlobalLock, memory)
	if at == 0 {
		value(procGlobalFree, memory)
		return err
	}
	// #nosec G103 -- The call reads the memory before it returns.
	value(procRtlMoveMemory, at, uintptr(unsafe.Pointer(&c.data[0])), uintptr(len(c.data)))
	value(procGlobalUnlock, memory)
	// The clipboard owns the memory once it took it.
	if err := check(procSetClipboardData, format, memory); err != nil {
		value(procGlobalFree, memory)
		return err
	}
	return nil
}
