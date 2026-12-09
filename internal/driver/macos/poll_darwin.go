//go:build darwin

package macos

import (
	"context"
	"time"
)

// pollInterval spaces the queries of the driver's polling loop: windows,
// the frontmost application, the pointer, sizes and the screen. Each query
// is a round trip to the bridge.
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
