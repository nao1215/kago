//go:build windows

package windows

import (
	"context"
	"time"
)

// pollInterval spaces the queries of the driver's polling loop: windows,
// foreground, the pointer, sizes and the screen.
const pollInterval = 15 * time.Millisecond

// poll calls check at once and then every pollInterval until check reports done
// or fails. When ctx ends first, poll returns expired(ctx.Err()), or
// ctx.Err() when expired is nil. It is the Windows driver's only polling
// loop: Win32 notifies no window size, pointer position or pixel change to
// a process that does not own the window.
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
