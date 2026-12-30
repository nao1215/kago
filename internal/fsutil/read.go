package fsutil

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Unbounded is the limit of ReadRegular for a file read whole, such as a
// fixture source the spec author chose.
const Unbounded = math.MaxInt64 - 1

// ReadRegular reads the file OpenRegular opens and fails when it holds more
// than limit bytes.
func ReadRegular(path string, limit int64) ([]byte, error) {
	file, err := OpenRegular(nil, path)
	if err != nil {
		return nil, err
	}
	return ReadLimited(file, path, limit)
}

// ReadLimited reads file whole, fails when it holds more than limit bytes,
// and closes it.
func ReadLimited(file *os.File, path string, limit int64) (data []byte, err error) {
	defer func() { err = errors.Join(err, file.Close()) }()
	data, err = io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("%s: larger than %d bytes", path, limit)
	}
	return data, err
}

// FilesNamed lists the entries of dir whose names end in one of suffixes,
// sorted by name; a dir that does not exist has none. It reads dir instead
// of globbing it, because dir can hold the characters of a pattern, such as
// a route directory named [id].
func FilesNamed(dir string, suffixes ...string) ([]string, error) {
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
