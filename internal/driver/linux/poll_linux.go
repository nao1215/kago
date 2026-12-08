//go:build linux

package linux

import "time"

// inputPoll spaces pointer, button and focus queries that follow one input
// event; linuxhost.PollInterval spaces the others.
const inputPoll = 2 * time.Millisecond
