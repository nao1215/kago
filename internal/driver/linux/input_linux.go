//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linuxhost"
)

// Input injects events into the private display.
func (s *session) Input(ctx context.Context, in driver.Input) error {
	return s.bounded(ctx, func(ctx context.Context) error { return s.input(ctx, in) })
}

func (s *session) input(ctx context.Context, in driver.Input) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.prepareInput(ctx, in.Kind == driver.Key || in.Kind == driver.Type); err != nil {
		return err
	}
	// Held keys are released by the keycodes pressed: an application can
	// change the keymap while they are held.
	var held []xproto.Keycode
	defer func() { err = errors.Join(err, s.release(held)) }()
	for _, mod := range in.Modifiers {
		code, err := s.down(string(mod))
		if err != nil {
			return err
		}
		held = append(held, code)
	}
	switch in.Kind {
	case driver.Key:
		return s.chord(in.Text)
	case driver.Type:
		if err := s.premap(in.Text); err != nil {
			return err
		}
		for _, r := range in.Text {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := s.typeRune(ctx, r); err != nil {
				return err
			}
		}
		return nil
	default:
		return s.pointer(ctx, in)
	}
}

// down presses the key name and returns the keycode it pressed.
func (s *session) down(name string) (xproto.Keycode, error) {
	sym, err := symbol(name)
	if err != nil {
		return 0, err
	}
	code, _, err := s.mapping(sym)
	if err != nil {
		return 0, err
	}
	return code, s.fake(xproto.KeyPress, byte(code), 0)
}

// release releases codes in reverse order.
func (s *session) release(codes []xproto.Keycode) error {
	failures := make([]error, 0, len(codes))
	for i := len(codes) - 1; i >= 0; i-- {
		failures = append(failures, s.fake(xproto.KeyRelease, byte(codes[i]), 0))
	}
	return errors.Join(failures...)
}

// chord presses the keys of a driver.ParseChord value.
func (s *session) chord(text string) error {
	keys, err := driver.ParseChord(text)
	if err != nil {
		return err
	}
	return s.press(keys)
}

// press holds keys down in order, adding shift for a key on the shifted
// level, and releases the pressed keycodes in reverse.
func (s *session) press(keys []string) (err error) {
	var pressed []xproto.Keycode
	defer func() { err = errors.Join(err, s.release(pressed)) }()
	for _, name := range keys {
		sym, err := symbol(name)
		if err != nil {
			return err
		}
		code, shift, err := s.mapping(sym)
		if err != nil {
			return err
		}
		if shift {
			shiftCode, err := s.down("shift")
			if err != nil {
				return err
			}
			pressed = append(pressed, shiftCode)
		}
		if err := s.fake(xproto.KeyPress, byte(code), 0); err != nil {
			return err
		}
		pressed = append(pressed, code)
	}
	return nil
}
func (s *session) move(ctx context.Context, x, y int) error {
	if s.explicitWindow {
		geometry, err := xproto.GetGeometry(s.conn, xproto.Drawable(s.window)).Reply()
		if err != nil {
			return err
		}
		if x < 0 || y < 0 || x >= int(geometry.Width) || y >= int(geometry.Height) {
			return fmt.Errorf("pointer (%d, %d) is outside selected client %dx%d", x, y, geometry.Width, geometry.Height)
		}
	}
	// #nosec G115 -- Values come from the X11 keycode range or validated client coordinates.
	translated, err := xproto.TranslateCoordinates(s.conn, s.window, s.root, int16(x), int16(y)).Reply()
	if err != nil {
		return err
	}
	if err := xproto.WarpPointerChecked(s.conn, 0, s.root, 0, 0, 0, 0, translated.DstX, translated.DstY).Check(); err != nil {
		return err
	}
	// Pointer events reach the top-level client under the pointer, which
	// can be another client's window above the selected one.
	var under xproto.Window
	err = awaitPointer(ctx, translated.DstX, translated.DstY, func() (*xproto.QueryPointerReply, error) {
		pointer, err := xproto.QueryPointer(s.conn, s.root).Reply()
		if err == nil {
			under = pointer.Child
		}
		return pointer, err
	})
	if err == nil {
		s.recipient = under
		s.Event("pointer moved", map[string]any{"root": []int{int(translated.DstX), int(translated.DstY)}, "window_under": uint32(under)})
	}
	return err
}

// clickGap is the XTEST delay, in milliseconds, before each repeated press of
// a multi-click. Chromium counted presses delivered without a gap as separate
// single clicks, so a double-click only placed the caret; the gap stays far
// inside every toolkit's double-click interval.
const clickGap = 30

// acknowledge waits until the server reports button down or up.
func (s *session) acknowledge(ctx context.Context, button byte, down bool) error {
	// Scroll buttons can be synthesized as an atomic press/release pair.
	if button > 3 {
		return nil
	}
	return awaitButton(ctx, button, down, func() (*xproto.QueryPointerReply, error) { return xproto.QueryPointer(s.conn, s.root).Reply() })
}

// releaseTimeout bounds the release of a button after a failure, when the
// operation's own deadline may have passed.
const releaseTimeout = time.Second

// hold presses button, runs during while it is held and releases it. Once
// the press is injected the button is released, also when the press is not
// acknowledged or during fails; that release runs with its own context
// bounded by releaseTimeout.
func (s *session) hold(ctx context.Context, button byte, delay uint32, during func() error) (err error) {
	if err := s.fake(xproto.ButtonPress, button, delay); err != nil {
		return err
	}
	defer func() {
		release := ctx
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
			defer cancel()
			release = cleanup
		}
		if releaseErr := s.fake(xproto.ButtonRelease, button, 0); releaseErr != nil {
			err = errors.Join(err, releaseErr)
			return
		}
		err = errors.Join(err, s.acknowledge(release, button, false))
	}()
	if err := s.acknowledge(ctx, button, true); err != nil {
		return err
	}
	return during()
}
func (s *session) pointer(ctx context.Context, in driver.Input) error {
	p := in.Points
	if len(p) < 2 {
		return fmt.Errorf("pointer action needs coordinates")
	}
	if err := s.move(ctx, p[0], p[1]); err != nil {
		return err
	}
	switch in.Kind {
	case driver.Move:
		return nil
	case driver.Drag:
		if len(p) != 4 {
			return fmt.Errorf("drag needs four coordinates")
		}
		return s.hold(ctx, 1, 0, func() error {
			for i := 1; i <= 5; i++ {
				if err := s.move(ctx, p[0]+(p[2]-p[0])*i/5, p[1]+(p[3]-p[1])*i/5); err != nil {
					return err
				}
			}
			return nil
		})
	case driver.Click, driver.Wheel:
		return s.clicks(ctx, in)
	default:
		return fmt.Errorf("unknown input %q", in.Kind)
	}
}
func (s *session) clicks(ctx context.Context, in driver.Input) error {
	button, count := byte(1), 1
	switch in.Button {
	case driver.Right:
		button = 3
	case driver.Middle:
		button = 2
	}
	if in.Count > 0 {
		count = in.Count
	}
	switch in.Kind {
	case driver.Wheel:
		if len(in.Points) != 3 {
			return fmt.Errorf("wheel needs three values")
		}
		count = in.Points[2]
		button = 5
		if count < 0 {
			count = -count
			button = 4
		}
	}
	if button > 3 {
		for range count {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := s.hold(ctx, button, 0, func() error { return nil }); err != nil {
				return err
			}
		}
		return nil
	}
	return s.multiClick(ctx, button, count)
}

// multiClick clicks button count times. The presses and releases before the
// last press are queued with it, without waiting for the server, so the
// presses reach the server clickGap apart. Waiting for each press and release
// to be acknowledged spaced them by client round trips, which on a loaded
// machine exceeded the toolkit's multi-click interval (Swing then saw two
// single clicks). Every queued press is followed by its release, and the last
// press is held as hold describes, so the button is released also when a
// request fails.
func (s *session) multiClick(ctx context.Context, button byte, count int) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	queued := make([]xtest.FakeInputCookie, 0, 2*(count-1))
	for i := range count - 1 {
		var delay uint32
		if i > 0 {
			delay = clickGap
		}
		queued = append(queued,
			xtest.FakeInputChecked(s.conn, xproto.ButtonPress, button, delay, s.root, 0, 0, 0),
			xtest.FakeInputChecked(s.conn, xproto.ButtonRelease, button, 0, s.root, 0, 0, 0))
	}
	var delay uint32
	if count > 1 {
		delay = clickGap
	}
	err = s.hold(ctx, button, delay, func() error { return nil })
	for _, cookie := range queued {
		err = errors.Join(err, cookie.Check())
	}
	return err
}

// prepareInput runs within the deadline Input sets.
func (s *session) prepareInput(ctx context.Context, keyboard bool) error {
	s.recipient = 0
	for {
		// A replacement subject can appear after the step selected its window.
		if err := s.awaitShown(ctx); err != nil {
			return err
		}
		if err := s.refreshTarget(ctx); err != nil {
			return err
		}
		if err := s.activate(ctx, keyboard); err == nil {
			return nil
		} else if !vanishedWindow(err) {
			return err
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("application focus did not settle after a window transition: %w", err)
		}
	}
}

func (s *session) typeRune(ctx context.Context, r rune) error {
	sym, err := symbol(string(r))
	if err != nil {
		return err
	}
	// Another client may have remapped a spare keycode since it was assigned.
	if epoch := s.keymapEpoch.Load(); epoch != s.unicodeEpoch {
		if _, err := s.retainUnicode(); err != nil {
			return err
		}
		s.unicodeEpoch = epoch
	}
	code, ok := s.unicode.lookup(sym)
	if !ok {
		if _, _, err := s.mapping(sym); err == nil {
			return s.press([]string{string(r)})
		}
		if code, err = s.unicodeKey(ctx, sym); err != nil {
			return err
		}
	}
	if err := s.fake(xproto.KeyPress, byte(code), 0); err != nil {
		return err
	}
	return s.fake(xproto.KeyRelease, byte(code), 0)
}

// errNoPing reports a client that does not advertise _NET_WM_PING.
var errNoPing = errors.New("it does not support _NET_WM_PING")

// AwaitInputRead pings the client that received the last input twice, or,
// when that client is unknown or gone, the selected client and then the
// subject, and waits for each answer. The receiving client can be another
// process than the selected client, such as a helper's dialog transient for
// it, and only its answer follows its reading of the input. A toolkit
// answers while reading its events, so the first answer follows every input
// event delivered before the ping. GDK answers while it reads, before it
// handles the events read with the ping, and reads again only after handling
// them, so the second answer follows the handling of the input. A client
// without _NET_WM_PING (Xt applications such as xeyes) returns at once.
func (s *session) AwaitInputRead(ctx context.Context) error {
	return s.bounded(ctx, s.awaitInputRead)
}

func (s *session) awaitInputRead(ctx context.Context) error {
	if err := s.fence(ctx); err != nil && !errors.Is(err, errNoPing) {
		return fmt.Errorf("application did not read its input: %w", err)
	}
	return nil
}

// fence pings the first of the fence targets that still exists twice, as
// AwaitInputRead describes, and returns an error wrapping errNoPing when
// that client cannot answer. It returns nil when every target is gone.
func (s *session) fence(ctx context.Context) error {
	for _, window := range fenceTargets(s.recipient, s.window, s.subject) {
		err := s.ping(ctx, window)
		if err == nil {
			err = s.ping(ctx, window)
		}
		if err == nil {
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

// ActiveClient returns the window labwc reports in _NET_ACTIVE_WINDOW.
// It reports 0 when the display session ended; the next operation reports why.
func (s *session) ActiveClient() uint64 {
	var active xproto.Window
	if err := s.bounded(context.Background(), func(context.Context) error {
		active = s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW")
		return nil
	}); err != nil {
		return 0
	}
	return uint64(active)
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
		supported = supported || xproto.Atom(protocol) == s.netWmPing
	}
	if !supported {
		return errNoPing
	}
	// Registered before the ping is sent, so the answer cannot arrive first.
	token, answered, forget := s.replies.expect(window)
	defer forget()
	event := xproto.ClientMessageEvent{Format: 32, Window: window, Type: s.wmProtocols, Data: xproto.ClientMessageDataUnionData32New([]uint32{uint32(s.netWmPing), token, uint32(window), 0, 0})}
	if err := xproto.SendEventChecked(s.conn, false, window, xproto.EventMaskNoEvent, string(event.Bytes())).Check(); err != nil {
		return err
	}
	// A toolkit can drop the ping of a window it destroyed while reading the
	// events before it, so a vanished window ends the wait.
	return linuxhost.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		select {
		case <-answered:
			return true, nil
		default:
		}
		exists, _, err := s.windowState(window)
		if err == nil && !exists {
			err = xproto.WindowError{BadValue: uint32(window)}
		}
		return false, err
	}, func(err error) error { return fmt.Errorf("it did not answer _NET_WM_PING: %w", err) })
}

func awaitPointer(ctx context.Context, x, y int16, query func() (*xproto.QueryPointerReply, error)) error {
	var pointer *xproto.QueryPointerReply
	return linuxhost.Poll(ctx, inputPoll, func() (bool, error) {
		var err error
		pointer, err = query()
		return err == nil && pointer.SameScreen && pointer.RootX == x && pointer.RootY == y, err
	}, func(err error) error {
		return fmt.Errorf("pointer did not reach (%d,%d), remained at (%d,%d): %w", x, y, pointer.RootX, pointer.RootY, err)
	})
}

func awaitButton(ctx context.Context, button byte, down bool, query func() (*xproto.QueryPointerReply, error)) error {
	mask := uint16(1) << (button + 7)
	return linuxhost.Poll(ctx, inputPoll, func() (bool, error) {
		pointer, err := query()
		return err == nil && (pointer.Mask&mask != 0) == down, err
	}, func(err error) error {
		return fmt.Errorf("button %d down=%t was not acknowledged: %w", button, down, err)
	})
}
