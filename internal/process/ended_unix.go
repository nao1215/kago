//go:build unix

package process

import "golang.org/x/sys/unix"

// Ended names how the child ended once Stop ran: the signals Stop sent,
// "SIGTERM" or "SIGTERM, then SIGKILL", and, when the launched process ended
// before them, its exit code or the signal that ended it.
func (c *Child) Ended(terminated, killed bool) (signals string, code int, crash string) {
	switch {
	case killed:
		signals = "SIGTERM, then SIGKILL"
	case terminated:
		signals = "SIGTERM"
	}
	if status, signal, exited := c.OwnStatus(); exited {
		code = status
		if signal != 0 {
			crash = unix.SignalName(signal)
		}
	}
	return signals, code, crash
}
