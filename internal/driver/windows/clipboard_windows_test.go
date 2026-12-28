//go:build windows

package windows

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"testing"
)

func TestDropFilesListsWidePaths(t *testing.T) {
	got := dropFiles([]string{`C:\a b.txt`, `C:\絵.txt`})
	if offset := binary.LittleEndian.Uint32(got); offset != dropFilesSize {
		t.Fatalf("the list starts at %d", offset)
	}
	if wide := binary.LittleEndian.Uint32(got[16:]); wide != 1 {
		t.Fatalf("wide = %d", wide)
	}
	if want := utf16Bytes("C:\\a b.txt\x00C:\\絵.txt\x00\x00"); !bytes.Equal(got[dropFilesSize:], want) {
		t.Fatalf("list = %x, want %x", got[dropFilesSize:], want)
	}
}

func TestBitmapV5IsBottomUpWithAlpha(t *testing.T) {
	picture := image.NewNRGBA(image.Rect(0, 0, 1, 2))
	picture.SetNRGBA(0, 0, color.NRGBA{R: 1, G: 2, B: 3, A: 4})
	picture.SetNRGBA(0, 1, color.NRGBA{R: 5, G: 6, B: 7, A: 255})
	got := bitmapV5(picture)
	if len(got) != bitmapV5Size+8 {
		t.Fatalf("%d bytes", len(got))
	}
	if want := []byte{7, 6, 5, 255, 3, 2, 1, 4}; !bytes.Equal(got[bitmapV5Size:], want) {
		t.Fatalf("pixels = %v, want %v", got[bitmapV5Size:], want)
	}
	if intent := binary.LittleEndian.Uint32(got[108:]); intent != bitmapIntent {
		t.Fatalf("intent = %d", intent)
	}
}
