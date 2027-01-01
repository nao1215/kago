//go:build linux

package x11

import (
	"context"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
	"github.com/nao1215/kago/internal/gui"
)

func (s *session) configureTarget(ctx context.Context) error {
	if s.sel.window == s.sel.subject && !s.sel.sized[s.sel.window] {
		if err := s.resize(ctx, s.sel.size[0], s.sel.size[1]); err != nil {
			return err
		}
		s.sel.sized[s.sel.window] = true
	}
	return s.watchDamage(s.sel.window)
}

// resize fixes the client dimensions and waits for geometry confirmation.
func (s *session) resize(ctx context.Context, width, height int) error {
	if err := gui.CheckSize(width, height); err != nil {
		return err
	}
	if _, err := s.sizeObservation(width, height); err != nil {
		return err
	}
	// #nosec G115 -- CheckSize bounded both dimensions to MaxSide.
	if err := xproto.ConfigureWindowChecked(s.conn, s.sel.window, xproto.ConfigWindowX|xproto.ConfigWindowY|xproto.ConfigWindowWidth|xproto.ConfigWindowHeight, []uint32{0, 0, uint32(width), uint32(height)}).Check(); err != nil {
		return err
	}
	timeout, cancel := context.WithTimeout(ctx, driver.OperationTimeout(ctx))
	defer cancel()
	if err := awaitSize(timeout, width, height, func() (*xproto.GetGeometryReply, error) {
		return s.sizeObservation(width, height)
	}); err != nil {
		return err
	}
	return nil
}

func awaitSize(ctx context.Context, width, height int, query func() (*xproto.GetGeometryReply, error)) error {
	var observed [2]int
	return kit.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		geometry, err := query()
		if err != nil {
			return false, err
		}
		observed = [2]int{int(geometry.Width), int(geometry.Height)}
		return observed == [2]int{width, height}, nil
	}, func(err error) error {
		return &gui.SizeError{Requested: [2]int{width, height}, Observed: observed, Err: err}
	})
}

func (s *session) sizeObservation(width, height int) (*xproto.GetGeometryReply, error) {
	geometry, err := xproto.GetGeometry(s.conn, xproto.Drawable(s.sel.window)).Reply()
	if err != nil {
		return nil, err
	}
	hints, err := s.property(s.sel.window, "WM_NORMAL_HINTS", xproto.AtomWmSizeHints, 18)
	if err != nil {
		return nil, err
	}
	return geometry, checkMinimum(width, height, geometry, minimumSize(hints))
}

func minimumSize(hints *xproto.GetPropertyReply) [2]int {
	if hints == nil || hints.Type != xproto.AtomWmSizeHints || hints.Format != 32 || len(hints.Value) < 28 || xgb.Get32(hints.Value)&16 == 0 {
		return [2]int{}
	}
	w, h := xgb.Get32(hints.Value[20:]), xgb.Get32(hints.Value[24:])
	if w > 0x7fffffff || h > 0x7fffffff {
		return [2]int{}
	}
	return [2]int{int(w), int(h)}
}

func checkMinimum(width, height int, actual *xproto.GetGeometryReply, minimum [2]int) error {
	if width >= minimum[0] && height >= minimum[1] {
		return nil
	}
	return &gui.SizeError{Requested: [2]int{width, height}, Observed: [2]int{int(actual.Width), int(actual.Height)}, Minimum: minimum, Hint: "WM_NORMAL_HINTS"}
}

// Resize confirms the subject's geometry without changing the Xwayland screen.
func (s *session) Resize(ctx context.Context, width, height int) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		s.sel.explicit = false
		return kit.Resize(&s.sel.size, &s.sel.sized, width, height, func() error {
			return s.refreshTarget(ctx)
		})
	})
}
