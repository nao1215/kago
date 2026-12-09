package driver

import (
	"context"
	"time"
)

// Poll calls check at once and then every interval until check reports
// done or fails. When ctx ends first, Poll returns expired(ctx.Err()), or
// ctx.Err() when expired is nil. It is every driver's only polling loop,
// for what its display server does not notify to a process that does not
// own the window: geometry, activation, the pointer, and on Windows and
// macOS the pixels.
func Poll(ctx context.Context, interval time.Duration, check func() (bool, error), expired func(error) error) error {
	ticker := time.NewTicker(interval)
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

// Pause waits d, such as the time between the presses of a double click,
// or until ctx ends.
func Pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
