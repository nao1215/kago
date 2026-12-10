package spec

import (
	"os"
	"runtime"
)

// host is what the spec reads of the machine kago runs on: the system,
// whose rules the private home and the shell of shell: true follow, and
// the environment and files that choose the shell. The code that depends
// on the system takes a host, so a test on one system covers the others.
type host struct {
	goos   string
	getenv func(string) string
	isFile func(string) bool
}

// thisHost is the machine kago runs on, and the only place the spec reads
// runtime.GOOS.
var thisHost = host{goos: runtime.GOOS, getenv: os.Getenv, isFile: func(path string) bool {
	// #nosec G703 -- SystemRoot, COMSPEC and KAGO_SHELL are machine configuration, not spec input; Stat only reads metadata.
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}}
