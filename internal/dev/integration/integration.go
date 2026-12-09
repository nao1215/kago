//go:build e2e && (linux || windows || darwin)

// Package integration exercises the CLI and the drivers against the test
// application: the Linux drivers with it as an X11 and as a Wayland client
// on a headless display, the Windows driver with it as a Win32 client on
// the interactive desktop, and the macOS driver with it as a Cocoa client
// on the desktop.
package integration
