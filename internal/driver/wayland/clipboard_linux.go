//go:build linux

package wayland

import (
	"context"

	"github.com/nao1215/kago/internal/driver"
)

// SetClipboard gives c to sway, which offers it to the focused client.
func (s *session) SetClipboard(ctx context.Context, c driver.Clipboard) error {
	return s.bounded(ctx, func(ctx context.Context) error { return s.Host.SetClipboard(ctx, s.Display, c) })
}
