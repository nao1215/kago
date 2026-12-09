//go:build windows

package process

import "fmt"

// Ended names how the child ended once Stop ran: "TerminateJobObject" when
// Stop ended the job, and, when the launched process ended before that, its
// exit code or the exception that crashed it.
func (c *Child) Ended(terminated, _ bool) (signals string, code int, crash string) {
	if terminated {
		signals = "TerminateJobObject"
	}
	if status, _, exited := c.OwnStatus(); exited {
		code, crash = exitStatus(status)
	}
	return signals, code, crash
}

// statusNames are NTSTATUS values a crashed process exits with.
var statusNames = map[uint32]string{
	0xC0000005: "STATUS_ACCESS_VIOLATION",
	0xC000001D: "STATUS_ILLEGAL_INSTRUCTION",
	0xC0000094: "STATUS_INTEGER_DIVIDE_BY_ZERO",
	0xC00000FD: "STATUS_STACK_OVERFLOW",
	0xC0000374: "STATUS_HEAP_CORRUPTION",
	0xC0000409: "STATUS_STACK_BUFFER_OVERRUN",
	0xC000013A: "STATUS_CONTROL_C_EXIT",
	0x80000003: "STATUS_BREAKPOINT",
}

// exitStatus splits an exit code into the code of an ordinary exit and the
// name of the exception that ended a crashed process: a code with the error
// severity of NTSTATUS, such as 0xC0000005, is a crash.
func exitStatus(code int) (int, string) {
	// #nosec G115 -- Windows exit codes are 32-bit values, which int holds unchanged.
	status := uint32(code)
	if status < 0x80000000 {
		return code, ""
	}
	name := statusNames[status]
	if name == "" {
		name = "NTSTATUS"
	}
	return 0, fmt.Sprintf("%s (0x%08X)", name, status)
}
