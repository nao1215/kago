//go:build linux

package linux

import (
	"errors"
	"fmt"
	"sync"

	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/xproto"
)

func (s *session) events() {
	defer close(s.eventsDone)
	defer close(s.changes)
	borders := map[xproto.Window]uint16{}
	for {
		event, err := s.conn.WaitForEvent()
		if err != nil || event == nil {
			return
		}
		if _, ok := event.(xproto.MappingNotifyEvent); ok {
			s.keymapEpoch.Add(1)
		}
		if message, ok := event.(xproto.ClientMessageEvent); ok {
			s.pong(message)
			continue
		}
		switch e := event.(type) {
		case xproto.CreateNotifyEvent:
			if e.Parent == s.root {
				borders[e.Window] = e.BorderWidth
			}
			continue
		case xproto.ConfigureNotifyEvent:
			if e.Event == s.root && borderChanged(borders, e.Window, e.BorderWidth) {
				go s.recordRepaint(e.Window)
			}
		case xproto.DestroyNotifyEvent:
			delete(borders, e.Window)
		case damage.NotifyEvent:
			s.damageEvents.Add(1)
		case xproto.MapNotifyEvent, xproto.UnmapNotifyEvent, xproto.PropertyNotifyEvent:
		default:
			continue
		}
		select {
		case s.changes <- struct{}{}:
		default:
		}
	}
}

// pong hands a client's _NET_WM_PING reply to the ping that is waiting for
// it. The reply names the pinged window and carries kago's token.
func (s *session) pong(message xproto.ClientMessageEvent) {
	if message.Type != s.wmProtocols || message.Format != 32 || xproto.Atom(message.Data.Data32[0]) != s.netWmPing {
		return
	}
	s.replies.deliver(replyKey{window: xproto.Window(message.Data.Data32[2]), token: message.Data.Data32[1]})
}

// replyKey identifies an answer kago waits for: the window a client message
// names and the token kago chose for it.
type replyKey struct {
	window xproto.Window
	token  uint32
}

// replies hands the client messages that answer kago's requests to the
// operation waiting for each one. An operation registers its key before it
// sends the request, so its answer cannot arrive unregistered, and an answer
// nobody waits for, such as a reply to another client's ping or to a ping
// that timed out, is dropped without taking the place of another.
type replies struct {
	mu      sync.Mutex
	token   uint32
	waiting map[replyKey]chan struct{}
}

// expect registers a new token for window. It returns the token, a channel
// that closes when the answer arrives, and forget, which unregisters it.
func (r *replies) expect(window xproto.Window) (uint32, <-chan struct{}, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.waiting == nil {
		r.waiting = map[replyKey]chan struct{}{}
	}
	r.token++
	key, done := replyKey{window: window, token: r.token}, make(chan struct{})
	r.waiting[key] = done
	return key.token, done, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.waiting, key)
	}
}

// deliver completes the request registered for key, if any.
func (r *replies) deliver(key replyKey) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if done, ok := r.waiting[key]; ok {
		close(done)
		delete(r.waiting, key)
	}
}

// borderChanged records the border width of a top-level window and reports
// whether a known width changed.
func borderChanged(borders map[xproto.Window]uint16, window xproto.Window, width uint16) bool {
	old, known := borders[window]
	borders[window] = width
	return known && old != width
}

// repaint exposes window and every descendant so their clients paint again.
//
// XWayland flips a window-sized Present pixmap onto a top-level window even
// while the window still has an X11 border. When the window manager then
// removes the border, which moves the interior by the border width, XWayland
// shows the window black, in GetImage and on the compositor alike, and the
// client's next frame does not restore it. labwc removes the default
// one-pixel border of Xt clients such as xeyes right after they map, which
// races with their first flip. ClearArea with exposures set, sent after kago
// reads the ConfigureNotify, makes the clients paint a frame that stays.
// A window that is gone or input-only (BadWindow, BadDrawable, BadMatch)
// needs no repaint; every other error is returned.
func (s *session) repaint(window xproto.Window) error {
	if err := xproto.ClearAreaChecked(s.conn, true, window, 0, 0, 0, 0).Check(); err != nil && !vanishedWindow(err) {
		return err
	}
	tree, err := xproto.QueryTree(s.conn, window).Reply()
	if vanishedWindow(err) {
		return nil
	}
	if err != nil {
		return err
	}
	failures := make([]error, 0, len(tree.Children))
	for _, child := range tree.Children {
		failures = append(failures, s.repaint(child))
	}
	return errors.Join(failures...)
}

// recordRepaint repaints window off the event loop and keeps a failure for
// the next capture, whose frame the failed repaint can leave black.
func (s *session) recordRepaint(window xproto.Window) {
	err := s.repaint(window)
	if err == nil {
		return
	}
	s.repaintMu.Lock()
	defer s.repaintMu.Unlock()
	s.repaintErr = errors.Join(s.repaintErr, fmt.Errorf("repaint window %d after its border changed: %w", window, err))
}

// takeRepaintError returns and clears the repaint failures recorded since the last call.
func (s *session) takeRepaintError() error {
	s.repaintMu.Lock()
	defer s.repaintMu.Unlock()
	err := s.repaintErr
	s.repaintErr = nil
	return err
}
