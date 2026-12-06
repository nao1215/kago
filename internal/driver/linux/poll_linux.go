//go:build linux

package linux

import (
	"context"
	"time"
)

const (
	// windowPoll spaces window-tree, geometry and capture queries.
	windowPoll = 10 * time.Millisecond
	// inputPoll spaces pointer, button and focus queries that follow one input event.
	inputPoll = 2 * time.Millisecond
)

// poll calls check at once and then every interval until check reports done or
// fails. When ctx ends first, poll returns expired(ctx.Err()), or ctx.Err() when
// expired is nil. It is the driver's only polling loop: X11 offers no
// notification for these conditions.
func poll(ctx context.Context, every time.Duration, check func() (bool, error), expired func(error) error) error {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		done, err := check()
		if err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			if expired == nil {
				return ctx.Err()
			}
			return expired(ctx.Err())
		case <-ticker.C:
		}
	}
}
