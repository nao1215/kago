package engine

import (
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/frame"
	"github.com/nao1215/kago/internal/frame/frametest"
	"github.com/nao1215/kago/internal/report"
	"github.com/nao1215/kago/internal/result"
)

func TestPNGIO(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.png")
	img := frametest.Solid(3, 2, color.RGBA{R: 123, A: 255})
	if err := savePNG(path, img); err != nil {
		t.Fatal(err)
	}
	got, err := loadPNG(path)
	if err != nil {
		t.Fatal(err)
	}
	res, err := frame.Compare(img, got, nil, 0, 0)
	if err != nil || !res.Match || res.Percent != 0 {
		t.Fatal(res, err)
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

// TestFIFOEntryPoints proves a FIFO with no writer is rejected instead of
// blocking: as the metrics output and as an approved image. The run's test
// of sibling specs covers a FIFO among them.
func TestFIFOEntryPoints(t *testing.T) {
	dir := t.TempDir()
	metrics := filepath.Join(dir, "metrics")
	mkfifo(t, metrics)
	rss := uint64(1)
	if err := within(t, func() error { return report.WriteMetrics(metrics, []result.Result{{Name: "ok", RSSEnd: &rss}}) }); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("metrics output FIFO: %v", err)
	}
	baseline := filepath.Join(dir, "baseline.png")
	mkfifo(t, baseline)
	if err := within(t, func() error { _, err := loadPNG(baseline); return err }); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("approved image FIFO: %v", err)
	}
}
