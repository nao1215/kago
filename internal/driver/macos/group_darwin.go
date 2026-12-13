//go:build darwin

package macos

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"syscall"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
	"golang.org/x/sys/unix"
)

// ownedProcess starts the application in its own process group and owns
// the group: Stop signals it and Alive reports a process left in it, such
// as the application a launcher script started before it exited. A
// descendant that calls setsid or setpgid leaves the group, so kago neither
// waits for nor signals it, and its windows are not the application's.
// macOS refuses a signal to a group that holds only zombies with EPERM, so
// the group's live processes decide, not the signal's result.
func ownedProcess() process.Options {
	return process.Options{Attributes: &syscall.SysProcAttr{Setpgid: true}, Stop: func(pid int, force bool) error {
		sig := syscall.SIGTERM
		if force {
			sig = syscall.SIGKILL
		}
		err := syscall.Kill(-pid, sig)
		if err == nil || err == syscall.ESRCH {
			return nil
		}
		if live, listErr := groupProcesses(pid); listErr == nil && len(live) == 0 {
			return nil
		}
		return err
	}, Alive: func(pid int) bool {
		live, err := groupProcesses(pid)
		return err != nil || len(live) > 0
	}}
}

// zombie is the state of a process that exited and was not reaped yet.
const zombie = 5

// groupProcesses returns the processes of the process group, zombies left out.
func groupProcesses(group int) ([]int, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", group)
	if err != nil {
		return nil, fmt.Errorf("listing process group %d: %w", group, err)
	}
	pids := make([]int, 0, len(procs))
	for _, p := range procs {
		if p.Proc.P_stat != zombie {
			pids = append(pids, int(p.Proc.P_pid))
		}
	}
	return pids, nil
}

// residentMemory sums the resident sizes of pids as ps reports them, in
// kilobytes, and returns bytes.
func residentMemory(ctx context.Context, pids []int) (uint64, error) {
	if len(pids) == 0 {
		return 0, driver.ErrExited
	}
	list := make([]string, len(pids))
	for i, pid := range pids {
		list[i] = strconv.Itoa(pid)
	}
	out, err := process.Run(ctx, "", nil, "/bin/ps", "-o", "rss=", "-p", strings.Join(list, ","))
	// ps exits 1 when a process exited meanwhile; the others still count.
	if err != nil && len(out) == 0 {
		return 0, fmt.Errorf("ps: %w", err)
	}
	var total uint64
	for _, field := range strings.Fields(string(out)) {
		kb, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("ps reported %q: %w", field, err)
		}
		total += kb * 1024
	}
	return total, nil
}
