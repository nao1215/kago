//go:build windows

package process

import "strings"

// sameVariable reports whether two environment variable names are one
// variable: Windows names ignore case, as Path and PATH show.
func sameVariable(a, b string) bool { return strings.EqualFold(a, b) }
