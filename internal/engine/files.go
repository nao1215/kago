package engine

import (
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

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

// unbounded is the limit of readRegular for a file read whole, such as a
// fixture source the spec author chose.
const unbounded = math.MaxInt64 - 1

// readRegular reads the file fsutil.OpenRegular opens and fails when it holds more
// than limit bytes.
func readRegular(path string, limit int64) ([]byte, error) {
	file, err := fsutil.OpenRegular(nil, path)
	if err != nil {
		return nil, err
	}
	return readLimited(file, path, limit)
}

// readLimited reads file whole, fails when it holds more than limit bytes,
// and closes it.
func readLimited(file *os.File, path string, limit int64) (data []byte, err error) {
	defer func() { err = errors.Join(err, file.Close()) }()
	data, err = io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("%s: larger than %d bytes", path, limit)
	}
	return data, err
}

// filesNamed lists the entries of dir whose names end in one of suffixes,
// sorted by name; a dir that does not exist has none. It reads dir instead
// of globbing it, because dir can hold the characters of a pattern, such as
// a route directory named [id].
func filesNamed(dir string, suffixes ...string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if slices.ContainsFunc(suffixes, func(suffix string) bool { return strings.HasSuffix(entry.Name(), suffix) }) {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	return paths, nil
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
