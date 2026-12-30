//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jezek/xgb/xproto"

	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
)

// errNoPing reports a client that does not advertise _NET_WM_PING.
var errNoPing = errors.New("it does not support _NET_WM_PING")

// errHeld reports a client that, since the input, mapped a window transient
// for the pinged one instead of answering: it read the input and opened a
// dialog over the window
// that received it. A toolkit can run such a dialog without reading the
// window's events again until the dialog closes; SDL's X11 message box waits
// for a child process that shows the box. The input was read, so the fence
// ends there.
var errHeld = errors.New("it opened a dialog over the window")

// lastInput records where the last input went, for the input fence.
type lastInput struct {
	// recipient is the client that received the last input, 0 when unknown.
	recipient xproto.Window
	// mapped marks the windows mapped before the current input, so the
	// input fence can tell the dialogs the input opened.
	mapped uint64
	// activated is set once the fence waited for the window manager to
	// activate a window the input opened, so later fences of the same input
	// do not wait again.
	activated bool
}

// AwaitInputRead pings the client that received the last input twice, or,
// when that client is unknown or gone, the selected client and then the
// subject, and waits for each answer. The receiving client can be another
// process than the selected client, such as a helper's dialog transient for
// it, and only its answer follows its reading of the input. A toolkit
// answers while reading its events, so the first answer follows every input
// event delivered before the ping. GDK answers while it reads, before it
// handles the events read with the ping, and reads again only after handling
// them, so the second answer follows the handling of the input. A client
// without _NET_WM_PING (Xt applications such as xeyes) returns at once, and
// so does a client that maps a dialog transient for the pinged window before
// it answers, since that client read the input.
func (s *session) AwaitInputRead(ctx context.Context) error {
	return s.bounded(ctx, s.awaitInputRead)
}

func (s *session) awaitInputRead(ctx context.Context) error {
	if err := s.fence(ctx); err != nil && !errors.Is(err, errNoPing) {
		return fmt.Errorf("application did not read its input: %w", err)
	}
	return s.awaitActivation(ctx)
}

// activationWait bounds how long the input fence waits for the window
// manager to activate a window the input opened. labwc activated a new
// window 330 ms after it mapped on a loaded CI runner.
const activationWait = time.Second

// awaitActivation waits, once per input, until the window manager activated
// one of the managed windows mapped since the input, or activationWait
// passed. The engine settles again when the active client changed, so the
// window that lost focus repaints its inactive state before a shot; without
// the wait, an activation later than the settling's quiet interval went
// unnoticed and the shot showed the window still active. A window manager
// that does not activate the window, or an input that opened none, costs
// nothing or the bound once; only the operation's own end is an error.
func (s *session) awaitActivation(ctx context.Context) error {
	if s.lastInput.activated {
		return nil
	}
	var opened []xproto.Window
	for _, window := range s.loop.mapped.since(s.lastInput.mapped) {
		attrs, err := xproto.GetWindowAttributes(s.conn, window).Reply()
		if err == nil && !attrs.OverrideRedirect && attrs.MapState == xproto.MapStateViewable {
			opened = append(opened, window)
		}
	}
	if len(opened) == 0 {
		return nil
	}
	s.lastInput.activated = true
	wait, cancel := context.WithTimeout(ctx, activationWait)
	defer cancel()
	err := kit.Poll(wait, linuxhost.PollInterval, func() (bool, error) {
		return slices.Contains(opened, s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW")), nil
	}, func(err error) error { return err })
	// The bound passing is not an error: the window manager may keep the
	// focus where it was.
	if err != nil && ctx.Err() == nil {
		return nil
	}
	return err
}

// fence pings the first of the fence targets that still exists twice, as
// AwaitInputRead describes, and returns an error wrapping errNoPing when
// that client cannot answer. It returns nil when every target is gone.
func (s *session) fence(ctx context.Context) error {
	for _, window := range fenceTargets(s.lastInput.recipient, s.sel.window, s.sel.subject) {
		err := s.ping(ctx, window)
		if err == nil {
			err = s.ping(ctx, window)
		}
		if err == nil || errors.Is(err, errHeld) {
			return nil
		}
		if !vanishedWindow(err) {
			return fmt.Errorf("client %d %w", window, err)
		}
	}
	return nil
}

// fenceTargets returns the windows to fence in order, without unknown (0)
// or repeated windows.
func fenceTargets(windows ...xproto.Window) []xproto.Window {
	targets := make([]xproto.Window, 0, len(windows))
	for _, window := range windows {
		if window != 0 && !slices.Contains(targets, window) {
			targets = append(targets, window)
		}
	}
	return targets
}

// ping sends _NET_WM_PING to window and waits for its reply. A client answers
// after reading every event queued before the ping.
func (s *session) ping(ctx context.Context, window xproto.Window) error {
	protocols, err := s.property(window, "WM_PROTOCOLS", xproto.AtomAtom, 64)
	if err != nil {
		return err
	}
	supported := false
	for _, protocol := range card32s(protocols.Value) {
		supported = supported || xproto.Atom(protocol) == s.atoms.netWmPing
	}
	if !supported {
		return errNoPing
	}
	// Registered before the ping is sent, so the answer cannot arrive first.
	token, answered, forget := s.loop.replies.expect(window)
	defer forget()
	event := xproto.ClientMessageEvent{Format: 32, Window: window, Type: s.atoms.wmProtocols, Data: xproto.ClientMessageDataUnionData32New([]uint32{uint32(s.atoms.netWmPing), token, uint32(window), 0, 0})}
	if err := xproto.SendEventChecked(s.conn, false, window, xproto.EventMaskNoEvent, string(event.Bytes())).Check(); err != nil {
		return err
	}
	// A toolkit can drop the ping of a window it destroyed while reading the
	// events before it, so a vanished window ends the wait.
	return kit.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		select {
		case <-answered:
			return true, nil
		default:
		}
		exists, _, err := s.windowState(window)
		if err == nil && !exists {
			err = xproto.WindowError{BadValue: uint32(window)}
		}
		if err == nil && s.dialogOver(window, s.loop.mapped.since(s.lastInput.mapped)) {
			err = errHeld
		}
		return false, err
	}, func(err error) error { return fmt.Errorf("it did not answer _NET_WM_PING: %w", err) })
}

// dialogOver reports whether one of windows is transient for window, directly
// or through a WM_TRANSIENT_FOR chain.
func (s *session) dialogOver(window xproto.Window, windows []xproto.Window) bool {
	for _, current := range windows {
		for depth := 0; current != 0 && current != s.root && depth < 8; depth++ {
			current = s.propertyWindow(current, "WM_TRANSIENT_FOR")
			if current == window {
				return true
			}
		}
	}
	return false
}
