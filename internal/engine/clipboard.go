package engine

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"os"

	"github.com/nao1215/kago/internal/driver"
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

func (e *execution) clipboard(c spec.Clipboard) (driver.Clipboard, error) {
	switch {
	case c.Image != "":
		path, err := e.resolvePath("clipboard.image", "spec_file", e.expandField("image", c.Image))
		if err != nil {
			return driver.Clipboard{}, err
		}
		data, err := os.ReadFile(path) // #nosec G304 -- The spec names the picture, as it names fixtures.
		if err != nil {
			return driver.Clipboard{}, fmt.Errorf("clipboard.image: %w", err)
		}
		size, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return driver.Clipboard{}, fmt.Errorf("clipboard.image %s is no PNG file: %w", c.Image, err)
		}
		if err := driver.CheckSize(size.Width, size.Height); err != nil {
			return driver.Clipboard{}, fmt.Errorf("clipboard.image %s: %w", c.Image, err)
		}
		return driver.Clipboard{PNG: data}, nil
	case len(c.Files) > 0:
		var files []string
		for _, name := range c.Files {
			path, err := e.resolvePath("clipboard.files", "workdir_file", e.expandField("files", name))
			if err != nil {
				return driver.Clipboard{}, err
			}
			if _, err := os.Lstat(path); err != nil {
				return driver.Clipboard{}, fmt.Errorf("clipboard.files: %w", err)
			}
			files = append(files, path)
		}
		return driver.Clipboard{Files: files}, nil
	default:
		if err := e.vars.Guard("clipboard.text", *c.Text, false); err != nil {
			return driver.Clipboard{}, err
		}
		return driver.Clipboard{Text: e.expandField("text", *c.Text)}, nil
	}
}
