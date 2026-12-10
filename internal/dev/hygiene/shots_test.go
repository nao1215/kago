package hygiene

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nao1215/kago/internal/spec"
)

// Only consecutive shots with input between them pair up, also across a
// repeat, and a wait or a window selection is no input.
func TestInputBetweenShots(t *testing.T) {
	source := `version: '1'
app: {command: app, size: [8, 8]}
scenarios:
  - name: s
    steps:
      - shot: a
      - wait: {delay: 10ms}
      - shot: b
      - key: x
      - shot: c
      - repeat: {count: 2, steps: [{click: [1, 1]}, {shot: d}]}
      - shot: e
      - wheel: [1, 1, 1]
      - shot: f
        window: active
      - burst: [{key: x}, {key: y}]
      - shot: g
  - name: t
    steps:
      - key: x
      - shot: a
`
	suite, err := spec.Parse("pairs.kago.yaml", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{"s/b", "s/c"}, {"s/c", "s/d"}, {"s/e", "s/f"}, {"s/f", "s/g"}}
	if got := InputBetweenShots(suite); !reflect.DeepEqual(got, want) {
		t.Fatalf("pairs %v, want %v", got, want)
	}
}

// writeShot writes a 4x4 approved image of one colour.
func writeShot(t *testing.T, path string, c color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The path lies in the test's temporary directory.
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// K035 reports two approved images with input between them that hold the
// same pixels, and nothing once the input changes the second.
func TestIdenticalShotsGuard(t *testing.T) {
	dir := t.TempDir()
	source := "version: '1'\napp: {command: app, size: [4, 4]}\nscenarios:\n  - name: s\n    steps:\n      - shot: before\n      - click: [1, 1]\n      - shot: after\n"
	if err := os.WriteFile(filepath.Join(dir, "click.kago.yaml"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	shots := filepath.Join(dir, "__screens__", "linux-x11-4x4", "s")
	writeShot(t, filepath.Join(shots, "before.png"), color.RGBA{R: 1, A: 255})
	writeShot(t, filepath.Join(shots, "after.png"), color.RGBA{R: 1, A: 255})
	found, err := IdenticalShots(dir)
	if err != nil || len(found) != 1 {
		t.Fatalf("identical shots %q, %v; want one", found, err)
	}
	writeShot(t, filepath.Join(shots, "after.png"), color.RGBA{G: 1, A: 255})
	if found, err := IdenticalShots(dir); err != nil || len(found) != 0 {
		t.Fatalf("changed shots reported as %q, %v", found, err)
	}
}
