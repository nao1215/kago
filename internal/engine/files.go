package engine

import (
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
)

// writeFile atomically replaces path with the private file write produces, creating parent directories.
func writeFile(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	return errors.Join(writeIn(root, filepath.Base(path), write), root.Close())
}

// writeIn atomically replaces name beneath root with the private file write
// produces, creating parent directories beneath root.
func writeIn(root *os.Root, name string, write func(io.Writer) error) error {
	dir := filepath.Dir(name)
	if err := root.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp := filepath.Join(dir, ".kago-"+rand.Text())
	f, err := root.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = errors.Join(write(f), f.Close())
	if err == nil {
		err = root.Rename(temp, name)
	}
	if err != nil {
		// The temporary file remains only when the write or the rename failed.
		return errors.Join(err, root.Remove(temp))
	}
	return nil
}

// writeBytes atomically replaces path with data.
func writeBytes(path string, data []byte) error {
	return writeFile(path, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// DecodePNG checks dimensions before allocating a decoded frame.
func DecodePNG(r io.ReadSeeker) (*image.RGBA, error) {
	config, err := png.DecodeConfig(r)
	if err != nil {
		return nil, err
	}
	if driver.CheckSize(config.Width, config.Height) != nil {
		return nil, fmt.Errorf("PNG dimensions exceed frame limit")
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	decoded, err := png.Decode(r)
	if err != nil {
		return nil, err
	}
	img := image.NewRGBA(decoded.Bounds())
	draw.Draw(img, img.Bounds(), decoded, decoded.Bounds().Min, draw.Src)
	return img, nil
}

func loadPNG(path string) (_ *image.RGBA, err error) {
	f, err := openRegular(nil, path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return DecodePNG(f)
}

// savePNG writes a screenshot, an approved image or another image artifact;
// a failure is KGO5001.
func savePNG(path string, img *image.RGBA) error {
	return unsaved(writeFile(path, func(w io.Writer) error { return png.Encode(w, img) }))
}

// unsaved classifies a failed write of a scenario's generated artifact as
// KGO5001, which the CLI reports with exit code 5.
func unsaved(err error) error {
	if err == nil {
		return nil
	}
	return diag.Output.Errorf("%w", err)
}

// errNotRegular reports a path that names something other than a regular
// file, such as a FIFO, a socket or a device.
var errNotRegular = errors.New("is not a regular file")

// unbounded is the limit of readRegular for a file read whole, such as a
// fixture source the spec author chose.
const unbounded = math.MaxInt64 - 1

// openRegular opens the regular file at path for reading, beneath root unless
// root is nil. With writeFile it is the engine's only open of a file by name.
// The open does not block: a FIFO with no writer, which a blocking open waits
// on for good, is opened, found not to be a regular file and closed, and the
// error is an *fs.PathError wrapping errNotRegular.
func openRegular(root *os.Root, path string) (*os.File, error) {
	open := os.OpenFile
	if root != nil {
		open = root.OpenFile
	}
	file, err := open(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = &fs.PathError{Op: "open", Path: path, Err: errNotRegular}
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// readRegular reads the file openRegular opens and fails when it holds more
// than limit bytes.
func readRegular(path string, limit int64) ([]byte, error) {
	file, err := openRegular(nil, path)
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
