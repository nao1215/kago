package fsutil

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestReadRegularLimit reads a file up to its limit and fails one byte past it.
func TestReadRegularLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture")
	if err := os.WriteFile(path, []byte("1234"), 0600); err != nil {
		t.Fatal(err)
	}
	if data, err := ReadRegular(path, 4); err != nil || string(data) != "1234" {
		t.Fatalf("at the limit: %q, %v", data, err)
	}
	if _, err := ReadRegular(path, 3); err == nil || !strings.Contains(err.Error(), "larger than 3 bytes") {
		t.Fatalf("past the limit: %v", err)
	}
	if _, err := ReadRegular(filepath.Dir(path), Unbounded); err == nil {
		t.Fatal("a directory was read as a file")
	}
}

// TestFilesNamedReadsADirectoryNamedLikeAPattern lists the files with the
// suffixes in a directory whose name is a glob pattern, and none in a
// directory that does not exist.
func TestFilesNamedReadsADirectoryNamedLikeAPattern(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "[id]")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Skip("the file system has no such name")
	}
	for _, name := range []string{"b.kago.yml", "a.kago.yaml", "notes.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	spec := func(name string) bool {
		return strings.HasSuffix(name, ".kago.yaml") || strings.HasSuffix(name, ".kago.yml")
	}
	got, err := FilesNamed(dir, spec)
	want := []string{filepath.Join(dir, "a.kago.yaml"), filepath.Join(dir, "b.kago.yml")}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("FilesNamed = %v, %v; want %v", got, err, want)
	}
	if got, err := FilesNamed(filepath.Join(dir, "missing"), spec); err != nil || got != nil {
		t.Fatalf("missing directory: %v, %v", got, err)
	}
}
