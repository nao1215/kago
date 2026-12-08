//go:build linux

package linuxhost

import (
	"context"
	"time"
)

// PollInterval spaces the queries of a Linux driver's polling loop: the
// window tree, geometry, captures, the runtime directory and sockets.
const PollInterval = 10 * time.Millisecond

// Poll calls check at once and then every interval until check reports done
// or fails. When ctx ends first, Poll returns expired(ctx.Err()), or
// ctx.Err() when expired is nil. It is the Linux drivers' only polling loop,
// for conditions neither X11 nor sway notifies.
func Poll(ctx context.Context, every time.Duration, check func() (bool, error), expired func(error) error) error {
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
