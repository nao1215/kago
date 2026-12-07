package engine

import (
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"os"
	"path/filepath"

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
	// #nosec G304 -- The caller supplies a local spec, baseline or artifact path to this file operation.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return DecodePNG(f)
}

func savePNG(path string, img *image.RGBA) error {
	return writeFile(path, func(w io.Writer) error { return png.Encode(w, img) })
}
