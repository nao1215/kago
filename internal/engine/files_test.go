package engine

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPNGIO(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.png")
	img := solid(3, 2, color.RGBA{R: 123, A: 255})
	if err := savePNG(path, img); err != nil {
		t.Fatal(err)
	}
	got, err := loadPNG(path)
	if err != nil {
		t.Fatal(err)
	}
	result, err := compare(img, got, nil, 0, 0)
	if err != nil || !result.Match || result.Percent != 0 {
		t.Fatal(result, err)
	}
	if err := savePNG(filepath.Join(path, "child.png"), img); err == nil {
		t.Fatal("failed I/O accepted")
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPNG(path); err == nil {
		t.Fatal("invalid PNG accepted")
	}
}

// TestDecodePNGLimits proves an approved image whose header claims more
// pixels than a frame may hold is refused before its pixels are allocated,
// and a header with truncated pixel data fails instead of decoding a partial
// image.
func TestDecodePNGLimits(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, solid(2, 2, color.RGBA{R: 9, A: 255})); err != nil {
		t.Fatal(err)
	}
	valid := encoded.Bytes()
	// The IHDR chunk follows the 8-byte signature: length, type, width,
	// height, five more bytes, then its CRC over type and data.
	resized := func(width, height uint32) []byte {
		data := bytes.Clone(valid)
		binary.BigEndian.PutUint32(data[16:], width)
		binary.BigEndian.PutUint32(data[20:], height)
		binary.BigEndian.PutUint32(data[29:], crc32.ChecksumIEEE(data[12:29]))
		return data
	}
	if _, err := DecodePNG(bytes.NewReader(resized(2, 2))); err != nil {
		t.Fatal("the rewritten header broke a valid PNG:", err)
	}
	if _, err := DecodePNG(bytes.NewReader(resized(1<<20, 1<<20))); err == nil || err.Error() != "PNG dimensions exceed frame limit" {
		t.Fatalf("oversized PNG: %v", err)
	}
	if _, err := DecodePNG(bytes.NewReader(valid[:33])); err == nil {
		t.Fatal("PNG without pixel data accepted")
	}
}

func FuzzDecodePNG(f *testing.F) {
	var seed bytes.Buffer
	if err := png.Encode(&seed, solid(2, 2, color.RGBA{A: 255})); err != nil {
		f.Fatal(err)
	}
	f.Add(seed.Bytes())
	f.Add([]byte("bad"))
	f.Fuzz(func(t *testing.T, data []byte) {
		img, err := DecodePNG(bytes.NewReader(data))
		if err == nil && (img == nil || img.Rect.Empty()) {
			t.Fatal("empty accepted image")
		}
	})
}

// TestFIFOEntryPoints proves a FIFO with no writer is rejected, or skipped
// as an unreadable sibling spec, instead of blocking: as a sibling of the
// selected spec, as the metrics output and as an approved image.
func TestFIFOEntryPoints(t *testing.T) {
	dir := t.TempDir()
	selected := filepath.Join(dir, "selected.kago.yaml")
	if err := os.WriteFile(selected, []byte("version: '1'\napp: {command: app, size: [8, 8]}\nscenarios: [{name: smoke, steps: [{shot: initial}]}]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	mkfifo(t, filepath.Join(dir, "blocked.kago.yaml"))
	if err := within(t, func() error { return checkDirectories([]string{selected}) }); err != nil {
		t.Fatal(err)
	}
	metrics := filepath.Join(dir, "metrics")
	mkfifo(t, metrics)
	rss := uint64(1)
	if err := within(t, func() error { return WriteMetrics(metrics, []Result{{Name: "ok", RSSEnd: &rss}}) }); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("metrics output FIFO: %v", err)
	}
	baseline := filepath.Join(dir, "baseline.png")
	mkfifo(t, baseline)
	if err := within(t, func() error { _, err := loadPNG(baseline); return err }); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("approved image FIFO: %v", err)
	}
}
