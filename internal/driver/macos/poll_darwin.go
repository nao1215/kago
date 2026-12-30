//go:build darwin

package macos

import (
	"context"
	"time"

	"github.com/nao1215/kago/internal/driver/internal/kit"
)

// pollInterval spaces the queries of the driver's polling loop: windows,
// the frontmost application, the pointer, sizes and the screen.
const pollInterval = 20 * time.Millisecond

// poll is kit.Poll at pollInterval: the window server notifies no window
// geometry, activation or pointer change to a process that does not own the
// window.
func poll(ctx context.Context, check func() (bool, error), expired func(error) error) error {
	return kit.Poll(ctx, pollInterval, check, expired)
}
