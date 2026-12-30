//go:build linux

package linux

import (
	"context"
	"time"

	"github.com/jezek/xgb/xproto"

	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
)

// remapAfter is how long a viewable client may stay unmapped by the
// compositor before kago maps it again, and how long kago waits after each
// remap before the next one.
const remapAfter = time.Second

// remapAttempts is how many times kago maps a client the compositor does not
// list again before it leaves the client as it is.
const remapAttempts = 4

// awaitShown waits until the compositor has mapped every viewable managed client, which
// wlroots lists in _NET_CLIENT_LIST. Xwayland can commit a client's first
// frame before the compositor has paired its wl_surface with the X11 window
// (seen under load: the WL_SURFACE_SERIAL message is handled after the
// commit). wlroots 0.19 maps a paired surface only on a later commit, and
// Xwayland sends none while it waits for a frame callback an unmapped surface
// never gets, so the client stays viewable on the X side but is never shown,
// raised or activated (wlroots fixed the race after 0.19). Unmapping and
// mapping the client again gives it a new wl_surface and a new pairing, which
// can lose the same race independently of the earlier one: on CI about one
// remap in 50 did, one in 10 with the CPU busy, while a won pairing was listed
// within 10 ms. A subject whose first frame and only remap both lost it never
// received a key. So a client still unlisted after remapAfter is mapped again
// after every further remapAfter, up to remapAttempts times, and one the
// compositor does not list after that is left as it is so that a client that
// never draws cannot stall later steps.
func (s *session) awaitShown(ctx context.Context) error {
	return awaitListed(ctx, remapAfter, func() ([]xproto.Window, error) {
		if err := s.currentLifetimes(ctx); err != nil {
			return nil, err
		}
		return s.unshownClients()
	}, s.remap, s.abandon)
}

// awaitListed polls hidden until it reports no client. A client it reports
// for interval is passed to remap, and again each time it is still reported
// interval after its last remap, up to remapAttempts times; one still
// reported interval after its last remap is passed to abandon, which must
// keep hidden from reporting it again. A deadline of ctx ends the wait
// without an error: the operation that needs the client reports it.
func awaitListed(ctx context.Context, interval time.Duration, hidden func() ([]xproto.Window, error), remap, abandon func(xproto.Window) error) error {
	type pending struct {
		// since is when the client was first reported or last remapped.
		since  time.Time
		remaps int
	}
	seen := map[xproto.Window]*pending{}
	return kit.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		windows, err := hidden()
		if err != nil || len(windows) == 0 {
			return true, err
		}
		waiting := false
		for _, window := range windows {
			client := seen[window]
			if client == nil {
				client = &pending{since: time.Now()}
				seen[window] = client
			}
			if time.Since(client.since) < interval {
				waiting = true
				continue
			}
			if client.remaps == remapAttempts {
				if err := abandon(window); err != nil {
					return false, err
				}
				continue
			}
			waiting = true
			if err := remap(window); err != nil {
				return false, err
			}
			client.remaps++
			client.since = time.Now()
		}
		return !waiting, nil
	}, func(error) error { return nil })
}

// abandon stops waiting for the compositor to list window.
func (s *session) abandon(window xproto.Window) error {
	if err := s.track(window); err != nil && !vanishedWindow(err) {
		return err
	}
	s.windows.abandoned[window] = true
	return nil
}

// unshownClients returns the viewable managed clients missing from
// _NET_CLIENT_LIST, leaving out clients kago already gave up on.
// Override-redirect windows such as menus are left out: the window manager does
// not manage them, wlroots did not list a Tk popup menu, and remapping one
// broke the menu's input grab.
func (s *session) unshownClients() ([]xproto.Window, error) {
	clients, err := s.clientWindows(s.root, 0)
	if err != nil || len(clients) == 0 {
		return nil, err
	}
	property, err := s.property(s.root, "_NET_CLIENT_LIST", xproto.AtomWindow, 1024)
	if err != nil {
		return nil, err
	}
	shown := map[xproto.Window]bool{}
	for _, window := range card32s(property.Value) {
		shown[xproto.Window(window)] = true
	}
	var hidden []xproto.Window
	for _, client := range clients {
		if !client.override && !shown[client.id] && !s.windows.abandoned[client.id] {
			hidden = append(hidden, client.id)
		}
	}
	return hidden, nil
}

// remap unmaps window and asks for it to be mapped again.
func (s *session) remap(window xproto.Window) error {
	if err := s.track(window); err != nil {
		return ignoreVanished(err)
	}
	s.windows.remapped[window] = true
	if err := xproto.UnmapWindowChecked(s.conn, window).Check(); err != nil {
		if vanishedWindow(err) {
			return nil
		}
		return err
	}
	if err := xproto.MapWindowChecked(s.conn, window).Check(); err != nil && !vanishedWindow(err) {
		return err
	}
	return nil
}
