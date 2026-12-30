//go:build linux

package linux

import (
	"context"
	"fmt"

	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/internal/kit"
)

// SetClipboard gives c to the compositor, which offers it to X11 clients as
// the owner of CLIPBOARD and converts it for them. It returns once the
// compositor owns the selection, as an application that pastes before that
// would get what was there. Later selections keep that owner, which converts
// the one the compositor has.
func (s *session) SetClipboard(ctx context.Context, c driver.Clipboard) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		if err := s.Host.SetClipboard(ctx, s.wayland, c); err != nil {
			return err
		}
		return kit.Poll(ctx, inputPoll, func() (bool, error) {
			// wlroots takes both selections with one window.
			bridge, err := s.selectionOwner("CLIPBOARD_MANAGER")
			if err != nil || bridge == 0 {
				return false, err
			}
			owner, err := s.selectionOwner("CLIPBOARD")
			return owner == bridge, err
		}, func(err error) error { return fmt.Errorf("clipboard: the compositor did not take CLIPBOARD: %w", err) })
	})
}

// selectionOwner is the window that owns the named selection, 0 for none.
func (s *session) selectionOwner(name string) (xproto.Window, error) {
	atom, err := s.atom(name)
	if err != nil {
		return 0, err
	}
	reply, err := xproto.GetSelectionOwner(s.conn, atom).Reply()
	if err != nil {
		return 0, err
	}
	return reply.Owner, nil
}
