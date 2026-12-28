package engine

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/flight"
	"github.com/nao1215/kago/internal/spec"
)

// clipboardRun is an execution with a workdir, a spec directory and a driver
// that keeps what was copied.
func clipboardRun(t *testing.T) (*execution, *fakeDriver, string) {
	t.Helper()
	specdir, temp := t.TempDir(), t.TempDir()
	device := &fakeDriver{}
	root, err := os.OpenRoot(temp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	return &execution{device: flight.Wrap(device, flight.New(nil)), work: &workdir{dir: temp, root: root}, vars: spec.NewVariables(temp, filepath.Join(specdir, "a.kago.yaml"), "s")}, device, specdir
}

func TestClipboardStepCopiesWhatItNames(t *testing.T) {
	e, device, specdir := clipboardRun(t)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewGray(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specdir, "owl.png"), picture.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	workdir := e.vars["workdir"]
	for _, name := range []string{"a b.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(workdir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	text := "in ${scenario}"
	for _, c := range []spec.Clipboard{{Text: &text}, {Image: "owl.png"}, {Files: []string{"a b.txt", "${workdir}/c.txt"}}} {
		if err := e.copy(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	want := []driver.Clipboard{{Text: "in s"}, {PNG: picture.Bytes()}, {Files: []string{filepath.Join(workdir, "a b.txt"), filepath.Join(workdir, "c.txt")}}}
	same := func(a, b driver.Clipboard) bool {
		return a.Text == b.Text && bytes.Equal(a.PNG, b.PNG) && slices.Equal(a.Files, b.Files)
	}
	if !slices.EqualFunc(device.copied, want, same) {
		t.Fatalf("copied %+v, want %+v", device.copied, want)
	}
}

func TestClipboardStepRejectsWhatCannotBeCopied(t *testing.T) {
	e, device, specdir := clipboardRun(t)
	if err := os.WriteFile(filepath.Join(specdir, "a.png"), []byte("GIF89a"), 0600); err != nil {
		t.Fatal(err)
	}
	nul := "a\x00b"
	if err := os.Symlink(specdir, filepath.Join(e.work.dir, "out")); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	if err := os.Symlink(".", filepath.Join(e.work.dir, "alias")); err != nil {
		t.Fatal(err)
	}
	for want, c := range map[string]spec.Clipboard{
		"clipboard.image a.png is no PNG picture": {Image: "a.png"},
		"NUL":                             {Text: &nul},
		"path escapes from parent":        {Files: []string{"out/a.png"}},
		"\".\" is neither a file nor":     {Files: []string{"."}},
		"\"alias\" is neither a file nor": {Files: []string{"alias"}},
		"clipboard.files":                 {Files: []string{"gone.txt"}},
		"escapes the scenario workdir":    {Files: []string{"../a"}},
	} {
		if err := e.copy(context.Background(), c); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("copy %+v: %v, want %q", c, err, want)
		}
	}
	if len(device.copied) != 0 {
		t.Fatalf("copied %+v", device.copied)
	}
}
