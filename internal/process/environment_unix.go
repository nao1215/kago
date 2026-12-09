//go:build !windows

package process

// sameVariable reports whether two environment variable names are one
// variable: Unix names are case sensitive.
func sameVariable(a, b string) bool { return a == b }
