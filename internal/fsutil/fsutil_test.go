package fsutil

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestOpenRegular opens a regular file, beneath a root and without one, and
// rejects a directory with an *fs.PathError wrapping ErrNotRegular.
func TestOpenRegular(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, c := range []struct {
		root *os.Root
		path string
	}{{nil, filepath.Join(dir, "notes.txt")}, {root, "notes.txt"}} {
		file, err := OpenRegular(c.root, c.path)
		if err != nil {
			t.Fatalf("OpenRegular(%q): %v", c.path, err)
		}
		data, err := io.ReadAll(file)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil || string(data) != "text" {
			t.Fatalf("OpenRegular(%q) read %q, %v", c.path, data, err)
		}
	}
	_, err = OpenRegular(nil, dir)
	var failed *fs.PathError
	if !errors.As(err, &failed) || !errors.Is(err, ErrNotRegular) || failed.Path != dir {
		t.Fatalf("OpenRegular(directory) = %v, want an *fs.PathError for %q wrapping ErrNotRegular", err, dir)
	}
}
