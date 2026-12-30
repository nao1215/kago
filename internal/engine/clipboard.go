package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/frame"
	"github.com/nao1215/kago/internal/fsutil"
	"github.com/nao1215/kago/internal/spec"
)

// copy puts what a clipboard step names on the clipboard. The files it names
// must be there now, as nobody can copy a file that is not.
func (e *execution) copy(ctx context.Context, c spec.Clipboard) error {
	content, err := e.clipboard(c)
	if err != nil {
		return err
	}
	return e.device.SetClipboard(ctx, content)
}

// maxPicture bounds the file of a copied picture.
const maxPicture = 64 << 20

func (e *execution) clipboard(c spec.Clipboard) (driver.Clipboard, error) {
	switch {
	case c.Image != "":
		return e.copiedPicture(c.Image)
	case len(c.Files) > 0:
		return e.copiedFiles(c.Files)
	default:
		if err := e.vars.Guard("clipboard.text", *c.Text, false); err != nil {
			return driver.Clipboard{}, err
		}
		text := e.expandField("text", *c.Text)
		if strings.ContainsRune(text, 0) {
			return driver.Clipboard{}, errors.New("clipboard.text holds a NUL character, which ends text on a clipboard")
		}
		return driver.Clipboard{Text: text}, nil
	}
}

func (e *execution) copiedPicture(name string) (driver.Clipboard, error) {
	path, err := e.resolvePath("clipboard.image", "spec_file", e.expandField("image", name))
	if err != nil {
		return driver.Clipboard{}, err
	}
	data, err := fsutil.ReadRegular(path, maxPicture)
	if err != nil {
		return driver.Clipboard{}, fmt.Errorf("clipboard.image: %w", err)
	}
	if _, err := frame.DecodePNG(bytes.NewReader(data)); err != nil {
		return driver.Clipboard{}, fmt.Errorf("clipboard.image %s is no PNG picture: %w", name, err)
	}
	return driver.Clipboard{PNG: data}, nil
}

// copiedFiles resolves the files of the workdir. A link that leads out of it
// is refused: an application that moves what is pasted would move a file of
// the machine.
func (e *execution) copiedFiles(names []string) (driver.Clipboard, error) {
	files := make([]string, len(names))
	all, err := e.work.root.Stat(".")
	if err != nil {
		return driver.Clipboard{}, err
	}
	for i, name := range names {
		path, err := e.resolvePath("clipboard.files", "workdir_file", e.expandField("files", name))
		if err != nil {
			return driver.Clipboard{}, err
		}
		inside, err := filepath.Rel(e.work.dir, path)
		if err != nil {
			return driver.Clipboard{}, err
		}
		info, err := e.work.root.Stat(inside)
		if err != nil {
			return driver.Clipboard{}, fmt.Errorf("clipboard.files: %w", err)
		}
		if os.SameFile(info, all) || !info.IsDir() && !info.Mode().IsRegular() {
			return driver.Clipboard{}, fmt.Errorf("clipboard.files %q is neither a file nor a folder of the workdir", name)
		}
		files[i] = path
	}
	return driver.Clipboard{Files: files}, nil
}
