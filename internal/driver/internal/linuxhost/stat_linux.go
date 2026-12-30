//go:build linux

package linuxhost

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"syscall"
)

// readStat reads and parses the stat file of a process at path into buf,
// which it grows and keeps for the next call: snapshot reads every process
// of the system on each poll of the Wayland driver, so the file is read with
// one open, the reads and a close, and without copies of its fields. The
// errors are those of os.ReadFile and of the parse before.
func readStat(path string, buf *[]byte) (residentProcess, error) {
	data, err := readInto(path, (*buf)[:0])
	*buf = data
	if err != nil {
		return residentProcess{}, err
	}
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return residentProcess{}, fmt.Errorf("malformed process stat %s", path)
	}
	fields := bytes.Fields(data[end+1:])
	if len(fields) < 22 {
		return residentProcess{}, fmt.Errorf("short process stat %s", path)
	}
	parent, err := strconv.Atoi(string(fields[1]))
	if err != nil {
		return residentProcess{}, err
	}
	pages, err := strconv.ParseUint(string(fields[21]), 10, 64)
	if err != nil {
		return residentProcess{}, err
	}
	group, err := strconv.Atoi(string(fields[2]))
	if err != nil {
		return residentProcess{}, err
	}
	return residentProcess{zombie: string(fields[0]) == "Z", parent: parent, group: group, pages: pages, started: string(fields[19])}, nil
}

// readInto appends the whole file at path to data.
func readInto(path string, data []byte) ([]byte, error) {
	fd, err := open(path)
	if err != nil {
		return data, &os.PathError{Op: "open", Path: path, Err: err}
	}
	for {
		if len(data) == cap(data) {
			// A stat file is a few hundred bytes.
			data = slices.Grow(data, max(512, cap(data)))
		}
		n, err := syscall.Read(fd, data[len(data):cap(data)])
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			_ = syscall.Close(fd) //nolint:errcheck // the read error is the one to report, as os.ReadFile does
			return data, &os.PathError{Op: "read", Path: path, Err: err}
		}
		if n <= 0 {
			break
		}
		data = data[:len(data)+n]
	}
	_ = syscall.Close(fd) //nolint:errcheck // os.ReadFile, which this replaces, does not report a failed close of a file it only read either
	return data, nil
}

// open opens path for reading, retrying an interrupted call.
func open(path string) (int, error) {
	for {
		fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if !errors.Is(err, syscall.EINTR) {
			return fd, err
		}
	}
}
