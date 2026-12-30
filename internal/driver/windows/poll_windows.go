//go:build windows

package windows

import (
	"context"
	"time"

	"github.com/nao1215/kago/internal/driver/internal/kit"
)

// pollInterval spaces the queries of the driver's polling loop: windows,
// foreground, the pointer, sizes and the screen.
const pollInterval = 15 * time.Millisecond

// poll is kit.Poll at pollInterval: Win32 notifies no window size,
// pointer position or pixel change to a process that does not own the
// window.
func poll(ctx context.Context, check func() (bool, error), expired func(error) error) error {
	return kit.Poll(ctx, pollInterval, check, expired)
}
