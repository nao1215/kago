//go:build linux

package linux

import (
	"context"
	"fmt"

	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/driver"
)

// SetClipboard gives c to the compositor, which offers it to X11 clients as
// the owner of CLIPBOARD and converts it for them. It returns once the
// compositor owns the selection, as an application that pastes before that
// would get what was there.
func (s *session) SetClipboard(ctx context.Context, c driver.Clipboard) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		clipboard, err := s.atom("CLIPBOARD")
		if err != nil {
			return err
		}
		owner := func() (xproto.Window, error) {
			reply, err := xproto.GetSelectionOwner(s.conn, clipboard).Reply()
			if err != nil {
				return 0, err
			}
			return reply.Owner, nil
		}
		before, err := owner()
		if err != nil {
			return err
		}
		if err := s.Host.SetClipboard(ctx, s.wayland, c); err != nil {
			return err
		}
		return driver.Poll(ctx, inputPoll, func() (bool, error) {
			now, err := owner()
			if err != nil || now == 0 {
				return false, err
			}
			// The compositor uses one window for every selection it takes.
			if s.bridge == 0 && now != before {
				s.bridge = now
			}
			return now == s.bridge, nil
		}, func(err error) error { return fmt.Errorf("clipboard: the compositor did not take CLIPBOARD: %w", err) })
	})
}
