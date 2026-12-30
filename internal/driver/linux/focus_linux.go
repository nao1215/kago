//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/driver/internal/kit"
)

// activeClient returns the active normal application client when it is not the subject.
func (s *session) activeClient() (xproto.Window, error) {
	active := s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW")
	if active == 0 || active == s.sel.subject {
		return 0, nil
	}
	clients, err := s.clientWindows(s.root, 0)
	if err != nil {
		return 0, err
	}
	for _, client := range clients {
		if client.id == active && !client.override {
			return active, nil
		}
	}
	return 0, nil
}

// activate prepares the selected client for input. Keyboard input needs the
// client active and focused; pointer input needs it on top of the stack. A
// transient of the client (its dialog) counts as the client: kago never takes
// focus or stacking from the application's own dialog. The client that
// receives the keys is recorded for the input fence.
func (s *session) activate(ctx context.Context, keyboard bool) error {
	if !keyboard {
		return s.raise(ctx)
	}
	return awaitFocus(ctx, s.sel.window, s.requestActivation, func() (xproto.Window, xproto.Window, error) {
		focus, err := xproto.GetInputFocus(s.conn).Reply()
		if err != nil {
			return 0, 0, err
		}
		// Keys reach the focused client, which can be a transient of the
		// selected client owned by another process.
		s.lastInput.recipient = s.focusAnchor(focus.Focus)
		return s.inputOwner(s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW")), s.inputOwner(focus.Focus), nil
	})
}

// focusAnchor returns the top-level client containing window.
func (s *session) focusAnchor(window xproto.Window) xproto.Window {
	for range 32 {
		if window == s.sel.window || window == 0 || window == s.root {
			return window
		}
		tree, err := xproto.QueryTree(s.conn, window).Reply()
		if err != nil {
			return window
		}
		if tree.Parent == s.root {
			return window
		}
		window = tree.Parent
	}
	return 0
}

// inputOwner returns s.sel.window for s.sel.window, its descendants and its transients,
// directly or through a WM_TRANSIENT_FOR chain; otherwise the top-level client.
func (s *session) inputOwner(window xproto.Window) xproto.Window {
	anchor := s.focusAnchor(window)
	for current, depth := anchor, 0; current != 0 && current != s.root && depth < 8; depth++ {
		if current == s.sel.window {
			return s.sel.window
		}
		current = s.propertyWindow(current, "WM_TRANSIENT_FOR")
	}
	return anchor
}

// requestInterval spaces repeated window manager requests. The window manager can
// drop an activation request for a client it has not finished mapping, which lags
// the X11 map on a busy machine, so one request is not enough.
const requestInterval = 100 * time.Millisecond

// repeatRequest polls done and, while it is false, sends request at most once per
// requestInterval. A satisfied condition sends nothing.
func repeatRequest(ctx context.Context, request func() error, done func() (bool, error)) error {
	var sent time.Time
	return kit.Poll(ctx, inputPoll, func() (bool, error) {
		ok, err := done()
		if err != nil || ok {
			return ok, err
		}
		if time.Since(sent) >= requestInterval {
			if err := request(); err != nil {
				return false, err
			}
			sent = time.Now()
		}
		return false, nil
	}, nil)
}

func awaitFocus(ctx context.Context, window xproto.Window, request func() error, query func() (xproto.Window, xproto.Window, error)) error {
	var active, focus xproto.Window
	err := repeatRequest(ctx, request, func() (bool, error) {
		var err error
		active, focus, err = query()
		return active == window && focus == window, err
	})
	if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return fmt.Errorf("window %d not active and focused (active=%d focus=%d): %w", window, active, focus, err)
	}
	return err
}

// requestActivation asks the window manager to activate and raise the selected client.
func (s *session) requestActivation() error {
	atom, err := s.atom("_NET_ACTIVE_WINDOW")
	if err != nil {
		return err
	}
	event := xproto.ClientMessageEvent{Format: 32, Window: s.sel.window, Type: atom, Data: xproto.ClientMessageDataUnionData32New([]uint32{2, 0, 0, 0, 0})}
	return xproto.SendEventChecked(s.conn, false, s.root, xproto.EventMaskSubstructureRedirect|xproto.EventMaskSubstructureNotify, string(event.Bytes())).Check()
}

// raise brings the selected client, or a transient above it, to the top of the
// stack for pointer input. The window manager receives a client's ConfigureWindow
// stacking as a request and labwc ignores its stack mode, so raising goes through
// activation.
func (s *session) raise(ctx context.Context) error {
	var top xproto.Window
	err := repeatRequest(ctx, s.requestActivation, func() (bool, error) {
		clients, err := s.clientWindows(s.root, 0)
		if err != nil {
			return false, err
		}
		top = 0
		for _, client := range clients {
			if !client.override {
				top = client.id
			}
		}
		return s.inputOwner(top) == s.sel.window, nil
	})
	if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return fmt.Errorf("window %d was not raised (top=%d): %w", s.sel.window, top, err)
	}
	return err
}
