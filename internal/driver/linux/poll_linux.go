//go:build linux

package linux

import "time"

const (
	// windowPoll spaces window-tree, geometry and capture queries.
	windowPoll = 10 * time.Millisecond
	// inputPoll spaces pointer, button and focus queries that follow one input event.
	inputPoll = 2 * time.Millisecond
)
