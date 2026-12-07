//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type residentProcess struct {
	parent  int
	group   int
	pages   uint64
	started string
}

// Memory sums RSS over a /proc process-tree snapshot, counting shared pages per process, not PSS.
func (s *session) Memory(ctx context.Context) (rss uint64, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		rss, err = s.memory(ctx)
		return err
	})
	return rss, err
}

func (s *session) memory(ctx context.Context) (uint64, error) {
	if s.app == nil {
		return 0, fmt.Errorf("application not launched")
	}
	// #nosec G115 -- The operating system page size is positive and fits uint64.
	rss, err := residentTree(ctx, "/proc", s.app.PID(), uint64(os.Getpagesize()))
	if err == nil {
		return rss, nil
	}
	pid := s.propertyWindow(s.window, "_NET_WM_PID")
	if pid == 0 {
		return 0, err
	}
	// The selected client belongs to the exclusively owned display, including detached launchers.
	// #nosec G115 -- The operating system page size is positive and fits uint64.
	return residentTree(ctx, "/proc", int(pid), uint64(os.Getpagesize()))
}

func residentTree(ctx context.Context, root string, pid int, pageSize uint64) (uint64, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0, err
	}
	processes := map[int]residentProcess{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		id, err := strconv.Atoi(entry.Name())
		if err != nil || !entry.IsDir() {
			continue
		}
		p, err := readResident(filepath.Join(root, entry.Name(), "stat"))
		if os.IsNotExist(err) || errors.Is(err, syscall.ESRCH) {
			continue
		}
		if err != nil {
			return 0, err
		}
		processes[id] = p
	}
	original, ok := processes[pid]

	children := map[int][]int{}
	for id, p := range processes {
		children[p.parent] = append(children[p.parent], id)
	}
	var queue []int
	if ok {
		queue = append(queue, pid)
	}
	for id, p := range processes {
		if p.group == pid {
			queue = append(queue, id)
		}
	}
	if len(queue) == 0 {
		return 0, fmt.Errorf("process group %d disappeared before RSS sample", pid)
	}
	seen := map[int]bool{}
	var pages uint64
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		n := processes[id].pages
		if ^uint64(0)-pages < n {
			return 0, fmt.Errorf("RSS sum overflow")
		}
		pages += n
		queue = append(queue, children[id]...)
	}
	if ok {
		current, err := readResident(filepath.Join(root, strconv.Itoa(pid), "stat"))
		if err != nil {
			return 0, err
		}
		if current.started != original.started {
			return 0, fmt.Errorf("process identity changed during RSS sample")
		}
	}
	if pageSize == 0 || pages > ^uint64(0)/pageSize {
		return 0, fmt.Errorf("RSS byte count overflow")
	}
	return pages * pageSize, nil
}

func readResident(path string) (residentProcess, error) {
	// #nosec G304 -- The path selects a numeric process directory in the supplied proc filesystem.
	data, err := os.ReadFile(path)
	if err != nil {
		return residentProcess{}, err
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return residentProcess{}, fmt.Errorf("malformed process stat %s", path)
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 22 {
		return residentProcess{}, fmt.Errorf("short process stat %s", path)
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil {
		return residentProcess{}, err
	}
	pages, err := strconv.ParseUint(fields[21], 10, 64)
	if err != nil {
		return residentProcess{}, err
	}
	group, err := strconv.Atoi(fields[2])
	if err != nil {
		return residentProcess{}, err
	}
	return residentProcess{parent: parent, group: group, pages: pages, started: fields[19]}, nil
}
