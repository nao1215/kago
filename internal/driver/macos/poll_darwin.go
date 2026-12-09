//go:build darwin

package macos

import (
	"context"
	"time"
)

// pollInterval spaces the queries of the driver's polling loop: windows,
// the frontmost application, the pointer, sizes and the screen.
const pollInterval = 20 * time.Millisecond

// poll calls check at once and then every pollInterval until check reports
// done or fails. When ctx ends first, poll returns expired(ctx.Err()), or
// ctx.Err() when expired is nil. The window server notifies no window
// geometry, activation or pointer change to a process that does not own the
// window.
func poll(ctx context.Context, check func() (bool, error), expired func(error) error) error {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		if done, err := check(); err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			if expired != nil {
				return expired(ctx.Err())
			}
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// pause waits d, such as the time between the presses of a double click,
// or until ctx ends.
func pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
