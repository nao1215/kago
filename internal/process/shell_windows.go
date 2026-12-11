//go:build windows

package process

import (
	"strings"
	"syscall"
)

// verbatimShell returns attributes that hand cmd.exe its arguments, the last
// one quoted as typed, as atago does: /S /C strips the first and last quote
// and runs what lies between them.
func verbatimShell(attributes *syscall.SysProcAttr, path string, args []string) *syscall.SysProcAttr {
	verbatim := syscall.SysProcAttr{}
	if attributes != nil {
		verbatim = *attributes
	}
	line := []string{syscall.EscapeArg(path)}
	if n := len(args); n > 0 {
		line = append(line, args[:n-1]...)
		line = append(line, `"`+args[n-1]+`"`)
	}
	verbatim.CmdLine = strings.Join(line, " ")
	return &verbatim
}
