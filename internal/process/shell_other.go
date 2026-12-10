//go:build !windows

package process

import "syscall"

// verbatimShell keeps the attributes: outside Windows a program receives
// its arguments as they are.
func verbatimShell(attributes *syscall.SysProcAttr, _ string, _ []string) *syscall.SysProcAttr {
	return attributes
}
