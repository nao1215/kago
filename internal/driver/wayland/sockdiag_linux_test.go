//go:build linux

package wayland

import (
	"encoding/binary"
	"os"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

func inodeOf(t *testing.T, fd int) uint32 {
	t.Helper()
	link, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
	if err != nil {
		t.Fatal(err)
	}
	inode, ok := socketInode(link)
	if !ok {
		t.Fatalf("%s is not a socket", link)
	}
	return inode
}

// The kernel reports bytes the receiver has not read, and none once it has.
func TestUnixSocketsReportsPeerAndUnreadBytes(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	closing(t, func() error { return unix.Close(fds[0]) })
	closing(t, func() error { return unix.Close(fds[1]) })
	app, compositor := inodeOf(t, fds[0]), inodeOf(t, fds[1])
	appSet, compositorSet := map[uint32]bool{app: true}, map[uint32]bool{compositor: true}

	if _, err := unix.Write(fds[1], []byte("event")); err != nil {
		t.Fatal(err)
	}
	sockets, err := unixSockets()
	if err != nil {
		t.Fatal(err)
	}
	if got := sockets[app]; got.peer != compositor || got.queued == 0 {
		t.Fatalf("application socket reported as %+v, want peer %d with bytes queued", got, compositor)
	}
	if !unreadInput(inputQueues(sockets, appSet, compositorSet), nil) {
		t.Fatal("unread bytes not detected")
	}

	// Bytes queued before the input are not the input's.
	if before := inputQueues(sockets, appSet, compositorSet); unreadInput(before, before) {
		t.Fatal("bytes queued before the input counted as unread input")
	}
	if _, err := unix.Read(fds[0], make([]byte, 16)); err != nil {
		t.Fatal(err)
	}
	sockets, err = unixSockets()
	if err != nil {
		t.Fatal(err)
	}
	if unreadInput(inputQueues(sockets, appSet, compositorSet), nil) {
		t.Fatalf("bytes reported unread after the read: %+v", sockets[app])
	}
	// A socket whose peer is not the compositor's never counts.
	if _, err := unix.Write(fds[1], []byte("x")); err != nil {
		t.Fatal(err)
	}
	sockets, err = unixSockets()
	if err != nil {
		t.Fatal(err)
	}
	if unreadInput(inputQueues(sockets, appSet, map[uint32]bool{}), nil) {
		t.Fatal("a socket to another peer counted as Wayland input")
	}
}

func TestSocketInodesFindsOwnSockets(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	closing(t, func() error { return unix.Close(fds[0]) })
	closing(t, func() error { return unix.Close(fds[1]) })
	inodes := socketInodes([]int{os.Getpid(), 1 << 30})
	if !inodes[inodeOf(t, fds[0])] || !inodes[inodeOf(t, fds[1])] {
		t.Fatal("own sockets missing")
	}
}

func TestParseAttrsRejectsOverrun(t *testing.T) {
	if _, err := parseAttrs([]byte{200, 0, 1, 0}); err == nil {
		t.Fatal("accepted an attribute longer than its message")
	}
	attrs, err := parseAttrs([]byte{8, 0, 2, 0, 7, 0, 0, 0})
	if err != nil || binary.NativeEndian.Uint32(attrs[2]) != 7 {
		t.Fatalf("got %v %v", attrs, err)
	}
}

func FuzzParseDiag(f *testing.F) {
	f.Add([]byte{16, 0, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		// Malformed input may fail; it must not panic or read out of bounds.
		if _, err := parseDiag(data, map[uint32]unixSocket{}); err != nil {
			return
		}
	})
}
