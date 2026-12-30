//go:build unix

package process

import "syscall"

// SignalGroup sends SIGTERM to the process group pid leads, or SIGKILL when
// force is set. A group that is gone (ESRCH) is no error: its processes
// ended already.
func SignalGroup(pid int, force bool) error {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	err := syscall.Kill(-pid, sig)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}
