package engine

import (
	"errors"
	"image"
	"image/png"
	"io"
	"io/fs"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/frame"
	"github.com/nao1215/kago/internal/fsutil"
)

func loadPNG(path string) (_ *image.RGBA, err error) {
	f, err := fsutil.OpenRegular(nil, path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return frame.DecodePNG(f)
}

// savePNG writes a screenshot, an approved image or another image artifact;
// a failure is KGO5001.
func savePNG(path string, img *image.RGBA) error {
	return unsaved(fsutil.WriteFile(path, func(w io.Writer) error { return png.Encode(w, img) }))
}

// unsaved classifies a failed write of a scenario's generated artifact as
// KGO5001, which the CLI reports with exit code 5.
func unsaved(err error) error {
	if err == nil {
		return nil
	}
	return diag.Output.Errorf("%w", err)
}

// kind names the type of a file that is not a regular file, for messages.
func kind(mode fs.FileMode) string {
	switch {
	case mode&fs.ModeSymlink != 0:
		return "symbolic link"
	case mode.IsDir():
		return "directory"
	case mode&fs.ModeNamedPipe != 0:
		return "named pipe"
	case mode&fs.ModeSocket != 0:
		return "socket"
	case mode&fs.ModeDevice != 0:
		return "device"
	}
	return "irregular file"
}
