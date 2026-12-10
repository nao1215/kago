//go:build windows

package process

import (
	"path/filepath"
	"strings"
	"syscall"
)

// verbatimShell returns attributes that hand cmd.exe the command of
// "/S /C command" verbatim, as atago does: Go writes the command line with
// the escaping of the C runtime, which cmd.exe does not undo, so an embedded
// double quote would reach the command as \". /S /C strips the first and
// last quote and runs what lies between them as typed. Any other start
// keeps the attributes it was given.
func verbatimShell(attributes *syscall.SysProcAttr, path string, args []string) *syscall.SysProcAttr {
	base := strings.ToLower(filepath.Base(path))
	if base != "cmd.exe" && base != "cmd" || len(args) != 3 || args[0] != "/S" || args[1] != "/C" {
		return attributes
	}
	verbatim := syscall.SysProcAttr{}
	if attributes != nil {
		verbatim = *attributes
	}
	verbatim.CmdLine = syscall.EscapeArg(path) + ` /S /C "` + args[2] + `"`
	return &verbatim
}
