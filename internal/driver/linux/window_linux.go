//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linuxhost"
	"github.com/nao1215/kago/internal/gui"
)

// selection tracks which windows the session addresses.
type selection struct {
	// title filters the subject's title; nil accepts any.
	title *regexp.Regexp
	// subject is the scenario's window, 0 before discovery.
	subject xproto.Window
	// window is the window steps address: the subject, or the window a step
	// selected when explicit is set.
	window   xproto.Window
	explicit bool
	// sized records the subjects kago placed and sized.
	sized map[xproto.Window]bool
	// captured is the window the last capture addressed.
	captured xproto.Window
}

// forget drops the roles and the sizing of a destroyed window, so a window
// that reuses its id is identified again through the subject filters.
func (sel *selection) forget(window xproto.Window) {
	delete(sel.sized, window)
	if sel.subject == window {
		sel.subject = 0
	}
	if sel.window == window {
		sel.window, sel.explicit = 0, false
	}
}

type clientWindow struct {
	id       xproto.Window
	override bool
}

func (s *session) excludeExisting(parent xproto.Window) error {
	tree, err := xproto.QueryTree(s.conn, parent).Reply()
	if err != nil {
		return err
	}
	for _, window := range tree.Children {
		s.windows.preexisting[window] = true
		if err := s.excludeExisting(window); err != nil && !vanishedWindow(err) {
			return err
		}
	}
	return nil
}

func (s *session) propertyWindow(window xproto.Window, name string) xproto.Window {
	property, err := s.property(window, name, xproto.GetPropertyTypeAny, 1)
	if err != nil || len(property.Value) != 4 {
		return 0
	}
	return xproto.Window(xgb.Get32(property.Value))
}

func (s *session) clientWindows(parent xproto.Window, depth int) ([]clientWindow, error) {
	if depth > 16 {
		return nil, fmt.Errorf("X11 client tree exceeds sixteen levels")
	}
	tree, err := xproto.QueryTree(s.conn, parent).Reply()
	if err != nil {
		return nil, err
	}
	var clients []clientWindow
	for _, window := range tree.Children {
		attrs, err := xproto.GetWindowAttributes(s.conn, window).Reply()
		if err != nil || attrs.MapState != xproto.MapStateViewable || attrs.Class != xproto.WindowClassInputOutput {
			continue
		}
		if s.windows.preexisting[window] {
			continue
		}
		// Evaluated lazily: top-level windows need no property round trips.
		if parent == s.root || s.propertyWindow(window, "WM_STATE") != 0 || s.propertyWindow(window, "_NET_WM_PID") != 0 {
			clients = append(clients, clientWindow{id: window, override: attrs.OverrideRedirect})
			continue
		}
		children, err := s.clientWindows(window, depth+1)
		if err != nil && !vanishedWindow(err) {
			return nil, err
		}
		clients = append(clients, children...)
	}
	return clients, nil
}

// nextSubject returns the scenario subject after an identity check. top is
// the child of the root that holds the current subject, or 0 when the subject
// is gone. A subject keeps its identity while it exists: one reparented below
// another window lives on as the top-level that holds it, mapped or not yet,
// as Tk reparents each toplevel into a wrapper it maps later. Only a subject
// that is gone is replaced, by the first normal client of clients.
func nextSubject(top xproto.Window, clients []clientWindow) xproto.Window {
	if top != 0 {
		return top
	}
	for _, client := range clients {
		if !client.override {
			return client.id
		}
	}
	return 0
}

// eligibleClients lists the mapped application clients whose title matches the
// app's window_title, or all of them without one.
func (s *session) eligibleClients() ([]clientWindow, error) {
	clients, err := s.clientWindows(s.root, 0)
	if err != nil || s.sel.title == nil {
		return clients, err
	}
	eligible := clients[:0]
	for _, client := range clients {
		if s.sel.title.MatchString(s.windowTitle(client.id)) {
			eligible = append(eligible, client)
		}
	}
	return eligible, nil
}

// topLevel returns the child of the root that contains window, window itself
// when it is one, or 0 when window no longer exists.
func (s *session) topLevel(window xproto.Window) (xproto.Window, error) {
	for range 32 {
		tree, err := xproto.QueryTree(s.conn, window).Reply()
		if err != nil {
			return 0, ignoreVanished(err)
		}
		if tree.Parent == s.root || tree.Parent == 0 {
			return window, nil
		}
		window = tree.Parent
	}
	return 0, fmt.Errorf("X11 window tree exceeds 32 levels")
}

func (s *session) windowState(window xproto.Window) (exists, mapped bool, err error) {
	if window == 0 {
		return false, false, nil
	}
	attrs, err := xproto.GetWindowAttributes(s.conn, window).Reply()
	var gone xproto.WindowError
	if errors.As(err, &gone) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, attrs.MapState == xproto.MapStateViewable, nil
}

// refreshTarget waits until the subject or selected client is mapped and
// configured; under driver.WithoutWindowWait an unmapped one returns
// driver.ErrWindowUnavailable instead.
func (s *session) refreshTarget(ctx context.Context) error {
	expired := func(err error) error {
		return fmt.Errorf("waiting for the scenario subject or selected client: %w", err)
	}
	return driver.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, expired(err)
		}
		if err := s.currentLifetimes(ctx); err != nil {
			return false, err
		}
		mapped, err := s.refreshIdentity()
		if err != nil {
			return false, err
		}
		if !mapped && linuxhost.Gone(s.App) {
			return false, driver.Exited("application exited without a mapped client window", s.App.Exit())
		}
		if !mapped && !driver.WaitsForWindow(ctx) {
			return false, driver.ErrWindowUnavailable
		}
		if !mapped {
			return false, nil
		}
		err = s.configureTarget(ctx)
		if err != nil && vanishedWindow(err) {
			return false, nil
		}
		return err == nil, err
	}, expired)
}

func (s *session) refreshIdentity() (bool, error) {
	exists, _, err := s.windowState(s.sel.subject)
	if err != nil {
		return false, err
	}
	var top xproto.Window
	if exists {
		if top, err = s.topLevel(s.sel.subject); err != nil {
			return false, err
		}
	}
	var clients []clientWindow
	if top == 0 {
		if clients, err = s.eligibleClients(); err != nil {
			return false, err
		}
	}
	s.sel.subject = nextSubject(top, clients)
	if s.sel.explicit {
		// A selected client that is gone or hidden, as a dialog an
		// application unmaps to close it, returns the step to the subject:
		// waiting for it to be mapped again would wait out the timeout.
		exists, mapped, err := s.windowState(s.sel.window)
		if err != nil {
			return false, err
		}
		if !exists || !mapped {
			s.sel.explicit = false
		}
	}
	if !s.sel.explicit {
		s.sel.window = s.sel.subject
	}
	_, mapped, err := s.windowState(s.sel.window)
	return mapped, err
}

// SelectWindow freezes the subject or active application client for one
// engine step. It waits for an active client, not for the subject.
func (s *session) SelectWindow(ctx context.Context, target gui.Window) error {
	return s.bounded(ctx, func(ctx context.Context) error { return s.selectWindow(ctx, target) })
}

func (s *session) selectWindow(ctx context.Context, target gui.Window) error {
	s.sel.explicit = false
	if err := s.awaitShown(ctx); err != nil {
		return err
	}
	if target == "" || target == gui.Subject {
		// Selecting the subject, which also ends a step-local selection,
		// does not wait for it: the subject can stay hidden while another
		// client is active, and every operation that needs it waits for it.
		_, err := s.refreshIdentity()
		return err
	}
	if target != gui.Active {
		return fmt.Errorf("unknown window selection %q", target)
	}
	// The subject can be hidden while another client is active, as a wizard
	// that replaces the main window: identify the subject without waiting
	// for it to map. The window manager activates a newly mapped client
	// asynchronously, so poll until it reports an application client other
	// than the subject, then wait for that client.
	err := driver.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		if _, err := s.refreshIdentity(); err != nil {
			return false, err
		}
		active, err := s.activeClient()
		if active != 0 {
			s.sel.window, s.sel.explicit = active, true
			return true, err
		}
		if err == nil && linuxhost.Gone(s.App) {
			err = driver.Exited("application exited without a mapped client window", s.App.Exit())
		}
		return false, err
	}, func(err error) error {
		return fmt.Errorf("window: %s found no active application client other than the subject (_NET_ACTIVE_WINDOW=%d, subject=%d, clients=%s): %w", gui.Active, s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW"), s.sel.subject, s.describeClients(), err)
	})
	if err != nil {
		return err
	}
	return s.refreshTarget(ctx)
}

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
	return driver.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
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

// mapStates names the X11 map states for diagnostics.
var mapStates = map[byte]string{xproto.MapStateUnmapped: "unmapped", xproto.MapStateUnviewable: "unviewable", xproto.MapStateViewable: "viewable"}

// describeClients lists, for diagnostics, every top-level window the
// application created with its id, kind, title, map state and _NET_WM_PID,
// marks the ones that can become the subject, and adds the clients the
// compositor lists as mapped.
func (s *session) describeClients() string {
	tree, err := xproto.QueryTree(s.conn, s.root).Reply()
	if err != nil {
		return "unavailable: " + err.Error()
	}
	var parts []string
	for _, window := range tree.Children {
		attrs, err := xproto.GetWindowAttributes(s.conn, window).Reply()
		if err != nil || s.windows.preexisting[window] || attrs.Class != xproto.WindowClassInputOutput {
			continue
		}
		kind := "normal"
		if attrs.OverrideRedirect {
			kind = "override-redirect"
		}
		title := s.windowTitle(window)
		part := fmt.Sprintf("%d %s %q map=%s pid=%d", window, kind, title, mapStates[attrs.MapState], s.propertyWindow(window, "_NET_WM_PID"))
		if attrs.MapState == xproto.MapStateViewable && !attrs.OverrideRedirect && (s.sel.title == nil || s.sel.title.MatchString(title)) {
			part += " candidate"
		}
		parts = append(parts, part)
	}
	listed := "unavailable"
	if property, err := s.property(s.root, "_NET_CLIENT_LIST", xproto.AtomWindow, 1024); err == nil {
		listed = fmt.Sprint(card32s(property.Value))
	}
	return fmt.Sprintf("[%s] _NET_CLIENT_LIST=%s", strings.Join(parts, ", "), listed)
}

func (s *session) windowTitle(window xproto.Window) string {
	if window == 0 {
		return ""
	}
	for _, name := range []string{"_NET_WM_NAME", "WM_NAME"} {
		property, err := s.property(window, name, xproto.GetPropertyTypeAny, 1024)
		if err == nil && len(property.Value) > 0 {
			return string(property.Value)
		}
	}
	return ""
}

// closeWindows sends WM_DELETE_WINDOW to every application client that lists
// it in WM_PROTOCOLS, as a window manager does when the user closes a window,
// and returns how many received it. Clients that vanish meanwhile are skipped.
func (s *session) closeWindows() (int, error) {
	clients, err := s.clientWindows(s.root, 0)
	if err != nil {
		return 0, ignoreVanished(err)
	}
	deleteWindow, err := s.atom("WM_DELETE_WINDOW")
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, client := range clients {
		protocols, err := s.property(client.id, "WM_PROTOCOLS", xproto.AtomAtom, 64)
		if client.override || err != nil || !slices.Contains(card32s(protocols.Value), uint32(deleteWindow)) {
			continue
		}
		event := xproto.ClientMessageEvent{Format: 32, Window: client.id, Type: s.atoms.wmProtocols, Data: xproto.ClientMessageDataUnionData32New([]uint32{uint32(deleteWindow), xproto.TimeCurrentTime, 0, 0, 0})}
		if err := xproto.SendEventChecked(s.conn, false, client.id, xproto.EventMaskNoEvent, string(event.Bytes())).Check(); err == nil {
			sent++
		}
	}
	return sent, nil
}
