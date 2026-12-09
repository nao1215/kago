//go:build !darwin

package main

import "errors"

// runCocoa fails: the Cocoa test client runs only on macOS.
func runCocoa() error { return errors.New("the Cocoa test client runs only on macOS") }
