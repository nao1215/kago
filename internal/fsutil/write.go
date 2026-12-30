package fsutil

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// WriteFile atomically replaces path with the private file write produces,
// creating parent directories. A reader sees the old file or the whole new
// one, never part of it.
func WriteFile(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	return errors.Join(WriteIn(root, filepath.Base(path), write), root.Close())
}

// WriteIn atomically replaces name beneath root with the private file write
// produces, creating parent directories beneath root.
func WriteIn(root *os.Root, name string, write func(io.Writer) error) error {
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

// WriteBytes atomically replaces path with data.
func WriteBytes(path string, data []byte) error {
	return WriteFile(path, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}
