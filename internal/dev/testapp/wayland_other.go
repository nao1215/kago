//go:build !linux

package main

import "errors"

// runWayland fails: the Wayland test client speaks the protocol through
// Linux-only sockets and shared memory.
func runWayland() error { return errors.New("the Wayland test client runs only on Linux") }
