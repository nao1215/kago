//go:build linux

package linuxhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
)

type residentProcess struct {
	// zombie is a process that exited and was not reaped yet.
	zombie  bool
	parent  int
	group   int
	pages   uint64
	started string
}

// snapshot reads every process of the proc filesystem at root. A process
// that exits while it is read is skipped.
func snapshot(ctx context.Context, root string) (map[int]residentProcess, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	processes := map[int]residentProcess{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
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
			return nil, err
		}
		processes[id] = p
	}
	return processes, nil
}

// tree returns pid, when present, the processes of its process group and
// their descendants, each once.
func tree(processes map[int]residentProcess, pid int) []int {
	children := map[int][]int{}
	for id, p := range processes {
		children[p.parent] = append(children[p.parent], id)
	}
	var queue []int
	if _, ok := processes[pid]; ok {
		queue = append(queue, pid)
	}
	for id, p := range processes {
		if p.group == pid {
			queue = append(queue, id)
		}
	}
	seen := map[int]bool{}
	var members []int
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		members = append(members, id)
		queue = append(queue, children[id]...)
	}
	return members
}

// GroupMembers returns pid, the processes of its process group and their
// descendants, from one snapshot of the proc filesystem at root.
func GroupMembers(ctx context.Context, root string, pid int) ([]int, error) {
	processes, err := snapshot(ctx, root)
	if err != nil {
		return nil, err
	}
	return tree(processes, pid), nil
}

// groupRuns reports whether a process of the process group is left in the proc
// filesystem at root, zombies left out. The leader answers for the group while
// it runs; every process is read only once it is gone. One look can miss a
// process that a launcher started after the listing and before it exited, so
// only a second look that finds none either says that the group ended.
func groupRuns(ctx context.Context, root string, group int) (bool, error) {
	if leader, err := readResident(filepath.Join(root, strconv.Itoa(group), "stat")); err == nil && leader.group == group && !leader.zombie {
		return true, nil
	}
	for range 2 {
		processes, err := snapshot(ctx, root)
		if err != nil {
			return false, err
		}
		for _, p := range processes {
			if p.group == group && !p.zombie {
				return true, nil
			}
		}
	}
	return false, nil
}

// residentTree sums the resident pages of pid, the processes of its process
// group and their descendants, from one snapshot of the proc filesystem at
// root, in bytes.
func residentTree(ctx context.Context, root string, pid int, pageSize uint64) (uint64, error) {
	processes, err := snapshot(ctx, root)
	if err != nil {
		return 0, err
	}
	original, ok := processes[pid]
	members := tree(processes, pid)
	if len(members) == 0 {
		return 0, fmt.Errorf("process group %d: %w", pid, driver.ErrExited)
	}
	var pages uint64
	for _, id := range members {
		n := processes[id].pages
		if ^uint64(0)-pages < n {
			return 0, fmt.Errorf("RSS sum overflow")
		}
		pages += n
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

// Memory sums the resident memory of app's process tree, as Resident does,
// and fails when the application was not launched.
func Memory(ctx context.Context, app *process.Child) (uint64, error) {
	if app == nil {
		return 0, errors.New("application not launched")
	}
	return Resident(ctx, app.PID())
}

// Resident sums the resident memory of pid, the processes of its process
// group and their descendants, in bytes. Shared pages count once per
// process: it is RSS, not PSS.
func Resident(ctx context.Context, pid int) (uint64, error) {
	// #nosec G115 -- The operating system page size is positive and fits uint64.
	return residentTree(ctx, "/proc", pid, uint64(os.Getpagesize()))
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
	return residentProcess{zombie: fields[0] == "Z", parent: parent, group: group, pages: pages, started: fields[19]}, nil
}
