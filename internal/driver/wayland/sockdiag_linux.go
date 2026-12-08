//go:build linux

package wayland

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Input is read when the application's end of its Wayland connection has
// nothing left to read. The kernel reports each Unix socket's peer and
// receive queue through sock_diag; the application's Wayland sockets are
// its sockets whose peer the compositor holds.

const (
	sockDiagByFamily = 20
	unixDiagPeer     = 2
	unixDiagRQLen    = 4
	udiagShowPeer    = 0x4
	udiagShowRQLen   = 0x10
	unixDiagReqSize  = 24
	unixDiagMsgSize  = 16
)

// unixSocket is one Unix socket as sock_diag reports it.
type unixSocket struct {
	peer   uint32
	queued uint32
}

// unixSockets lists every Unix socket of the network namespace by inode.
func unixSockets() (sockets map[uint32]unixSocket, err error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.NETLINK_SOCK_DIAG)
	if err != nil {
		return nil, fmt.Errorf("open sock_diag: %w", err)
	}
	defer func() { err = errors.Join(err, unix.Close(fd)) }()
	req := make([]byte, unix.NLMSG_HDRLEN+unixDiagReqSize)
	// #nosec G115 -- The request is a fixed 40 bytes.
	binary.NativeEndian.PutUint32(req[0:], uint32(len(req)))
	binary.NativeEndian.PutUint16(req[4:], sockDiagByFamily)
	binary.NativeEndian.PutUint16(req[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	body := req[unix.NLMSG_HDRLEN:]
	body[0] = unix.AF_UNIX
	binary.NativeEndian.PutUint32(body[4:], 0xffffffff)
	binary.NativeEndian.PutUint32(body[12:], udiagShowPeer|udiagShowRQLen)
	if err := unix.Sendto(fd, req, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, fmt.Errorf("query sock_diag: %w", err)
	}
	sockets = map[uint32]unixSocket{}
	buf := make([]byte, 1<<16)
	for {
		n, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil {
			return nil, fmt.Errorf("read sock_diag: %w", err)
		}
		done, err := parseDiag(buf[:n], sockets)
		if err != nil || done {
			return sockets, err
		}
	}
}

// parseDiag adds the sockets of one netlink datagram and reports whether
// the dump ended.
func parseDiag(data []byte, sockets map[uint32]unixSocket) (bool, error) {
	for len(data) >= unix.NLMSG_HDRLEN {
		length := int(binary.NativeEndian.Uint32(data))
		if length < unix.NLMSG_HDRLEN || length > len(data) {
			return false, errors.New("sock_diag message runs past its datagram")
		}
		kind := binary.NativeEndian.Uint16(data[4:])
		payload := data[unix.NLMSG_HDRLEN:length]
		data = data[min(len(data), (length+3)&^3):]
		switch kind {
		case unix.NLMSG_DONE:
			return true, nil
		case unix.NLMSG_ERROR:
			return false, errors.New("sock_diag refused the Unix socket dump")
		}
		if len(payload) < unixDiagMsgSize {
			continue
		}
		inode := binary.NativeEndian.Uint32(payload[4:])
		var s unixSocket
		attrs, err := parseAttrs(payload[unixDiagMsgSize:])
		if err != nil {
			return false, err
		}
		for kind, value := range attrs {
			switch {
			case kind == unixDiagPeer && len(value) >= 4:
				s.peer = binary.NativeEndian.Uint32(value)
			case kind == unixDiagRQLen && len(value) >= 4:
				s.queued = binary.NativeEndian.Uint32(value)
			}
		}
		sockets[inode] = s
	}
	return false, nil
}

// parseAttrs splits netlink route attributes by type.
func parseAttrs(data []byte) (map[uint16][]byte, error) {
	attrs := map[uint16][]byte{}
	for len(data) >= 4 {
		length := int(binary.NativeEndian.Uint16(data))
		if length < 4 || length > len(data) {
			return nil, errors.New("sock_diag attribute runs past its message")
		}
		attrs[binary.NativeEndian.Uint16(data[2:])] = data[4:length]
		aligned := (length + 3) &^ 3
		if aligned >= len(data) {
			break
		}
		data = data[aligned:]
	}
	return attrs, nil
}

// socketInodes returns the inodes of the sockets the processes hold open.
// A process that exits meanwhile is skipped.
func socketInodes(pids []int) map[uint32]bool {
	inodes := map[uint32]bool{}
	for _, pid := range pids {
		dir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			target, err := os.Readlink(filepath.Join(dir, entry.Name()))
			if err != nil {
				continue
			}
			if inode, ok := socketInode(target); ok {
				inodes[inode] = true
			}
		}
	}
	return inodes
}

func socketInode(link string) (uint32, bool) {
	rest, ok := strings.CutPrefix(link, "socket:[")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimSuffix(rest, "]"), 10, 32)
	return uint32(n), err == nil
}

// inputQueues returns how many bytes are queued for the application on each
// of its sockets whose peer the compositor holds, by socket inode.
func inputQueues(sockets map[uint32]unixSocket, application, compositor map[uint32]bool) map[uint32]uint32 {
	queues := map[uint32]uint32{}
	for inode := range application {
		if s, ok := sockets[inode]; ok && compositor[s.peer] {
			queues[inode] = s.queued
		}
	}
	return queues
}

// unreadInput reports whether a connection of the application holds bytes
// it did not hold before the input, now and before by inputQueues. A
// connection whose unread bytes are the ones it held before received none
// of the input: a helper thread's connection that never reads holds the
// compositor's first events for good.
func unreadInput(now, before map[uint32]uint32) bool {
	for inode, queued := range now {
		if queued > 0 && queued != before[inode] {
			return true
		}
	}
	return false
}
