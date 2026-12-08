//go:build linux

package wlwire

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// ShmBuffer is a wl_buffer over a shared-memory pool of its own, mapped
// into the client.
type ShmBuffer struct {
	// Pixels are the mapped bytes, Stride bytes per row.
	Pixels []byte
	// ID is the wl_buffer object.
	ID   uint32
	pool uint32
	c    *Conn
}

// NewShmBuffer creates a buffer of the given rows and format from the
// wl_shm object shm. The caller bounds the sizes.
func NewShmBuffer(c *Conn, shm uint32, width, height, stride int32, format uint32) (*ShmBuffer, error) {
	size := stride * height
	file, err := MemFile("kago-shm", nil)
	if err != nil {
		return nil, err
	}
	pixels, err := mapShared(file, int(size))
	if err != nil {
		return nil, err
	}
	// The compositor takes new ids in the order the client allocated
	// them, so the pool, created first, is allocated first.
	pool := c.NewID()
	b := &ShmBuffer{Pixels: pixels, ID: c.NewID(), pool: pool, c: c}
	err = errors.Join(
		c.Send(shm, shmCreatePool, (&Args{}).Uint(b.pool).FD(int(file.Fd())).Int(size)),
		c.Send(b.pool, poolCreateBuffer, (&Args{}).Uint(b.ID).Int(0).Int(width).Int(height).Int(stride).Uint(format)),
		file.Close(),
	)
	if err != nil {
		return nil, errors.Join(err, b.Destroy())
	}
	return b, nil
}

// Destroy destroys the buffer and its pool and unmaps the bytes.
func (b *ShmBuffer) Destroy() error {
	return errors.Join(b.c.Send(b.ID, bufferDestroy, nil), b.c.Send(b.pool, poolDestroy, nil), b.Unmap())
}

// Unmap unmaps the bytes of a buffer whose connection closed, which
// destroyed the buffer with it.
func (b *ShmBuffer) Unmap() error { return unix.Munmap(b.Pixels) }

// MemFile returns an anonymous memory file holding data.
func MemFile(name string, data []byte) (*os.File, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("create shared memory: %w", err)
	}
	file := os.NewFile(uintptr(fd), name)
	if len(data) > 0 {
		if _, err := file.Write(data); err != nil {
			return nil, errors.Join(err, file.Close())
		}
	}
	return file, nil
}

// mapShared sizes file and maps it shared and writable; file stays open.
// On failure file is closed.
func mapShared(file *os.File, size int) ([]byte, error) {
	if err := file.Truncate(int64(size)); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	pixels, err := unix.Mmap(int(file.Fd()), 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("map shared memory: %w", err), file.Close())
	}
	return pixels, nil
}
