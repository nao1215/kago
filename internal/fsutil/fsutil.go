// Package fsutil holds the file system operations kago does in one way
// everywhere: the atomic, private replacement of an output, the open of a
// file for reading that does not block on a FIFO, and the removal of a
// directory, whose behavior differs by operating system in a way kago has
// to absorb.
//
// Its only wait is Windows deletion's: a file or directory stays in use for
// a moment after the process that held it ended, as Go's testing package
// knows when it removes a test's temporary directory. It does not wait for
// an application's state; the engine waits for that on change
// notifications, files and approved images.
package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// ErrNotRegular reports a path that names something other than a regular
// file, such as a directory, a FIFO, a socket or a device.
var ErrNotRegular = errors.New("is not a regular file")

// OpenRegular opens the regular file at path for reading, beneath root unless
// root is nil. The open does not block: a FIFO with no writer, which a
// blocking open waits on for good on Linux and macOS, is opened, found not to
// be a regular file and closed, and the error is an *fs.PathError wrapping
// ErrNotRegular.
func OpenRegular(root *os.Root, path string) (*os.File, error) {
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
		err = &fs.PathError{Op: "open", Path: path, Err: ErrNotRegular}
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}
