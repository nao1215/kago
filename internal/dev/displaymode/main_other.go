//go:build !darwin

// Command displaymode sets the main display mode of a macOS CI runner; it
// has nothing to do on other systems.
package main

import (
	"fmt"
	"os"
)

func main() {
	if _, err := fmt.Fprintln(os.Stderr, "displaymode: only macOS displays are configured"); err != nil {
		os.Exit(2) // stderr cannot carry the error; the distinct exit code does.
	}
	os.Exit(1)
}
