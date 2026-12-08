//go:build !windows

package main

import "errors"

// runWin32 fails: the Win32 test client runs only on Windows.
func runWin32() error { return errors.New("the Win32 test client runs only on Windows") }
