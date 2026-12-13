//go:build linux

package linux

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/driver"
)

func TestPointerAcknowledgement(t *testing.T) {
	calls := 0
	err := awaitPointer(context.Background(), 900, 12, func() (*xproto.QueryPointerReply, error) {
		calls++
		if calls < 3 {
			return &xproto.QueryPointerReply{SameScreen: true, RootX: 640, RootY: 400}, nil
		}
		return &xproto.QueryPointerReply{SameScreen: true, RootX: 900, RootY: 12}, nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("accepted stale position: calls=%d err=%v", calls, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	err = awaitPointer(ctx, 900, 12, func() (*xproto.QueryPointerReply, error) {
		return &xproto.QueryPointerReply{SameScreen: true, RootX: 640, RootY: 400}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "remained at (640,400)") {
		t.Fatalf("stuck pointer accepted: %v", err)
	}
}

func TestButtonAcknowledgement(t *testing.T) {
	for _, down := range []bool{true, false} {
		calls := 0
		err := awaitButton(context.Background(), 1, down, func() (*xproto.QueryPointerReply, error) {
			calls++
			pressed := down
			if calls < 3 {
				pressed = !down
			}
			mask := uint16(0)
			if pressed {
				mask = xproto.ButtonMask1
			}
			return &xproto.QueryPointerReply{Mask: mask}, nil
		})
		if err != nil || calls != 3 {
			t.Fatal("unacknowledged button", calls, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := awaitButton(ctx, 1, true, func() (*xproto.QueryPointerReply, error) { return &xproto.QueryPointerReply{}, nil }); err == nil {
		t.Fatal("missing button accepted")
	}
}

// TestFailedPressAcknowledgementReleasesTheButton proves a click, double-click
// or drag whose injected press is never acknowledged still releases every
// pressed button, although the operation's deadline has passed.
func TestFailedPressAcknowledgementReleasesTheButton(t *testing.T) {
	for _, in := range []driver.Input{{Kind: driver.Click, Points: []int{0, 0}}, {Kind: driver.Click, Points: []int{0, 0}, Count: 2}, {Kind: driver.Drag, Points: []int{0, 0, 0, 0}}} {
		t.Run(string(in.Kind)+strconv.Itoa(in.Count), func(t *testing.T) {
			d := newFakeDisplay(t, func(r fakeRequest) []byte {
				switch r.major {
				case 38, 40: // QueryPointer, TranslateCoordinates: same screen at (0, 0), no button down.
					reply := fakeReply(nil)
					reply[1] = 1
					return reply
				}
				return nil
			})
			s := &session{conn: d.conn, root: 1}
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			if err := s.pointer(ctx, in); err == nil || !strings.Contains(err.Error(), "was not acknowledged") {
				t.Fatalf("unacknowledged press: %v", err)
			}
			released := d.matching(func(r fakeRequest) bool {
				return r.major == fakeExtensions["XTEST"] && r.body[0] == xproto.ButtonRelease && r.body[1] == 1
			})
			if want := max(in.Count, 1); len(released) != want {
				t.Fatalf("sent %d button releases after the failed press, want %d", len(released), want)
			}
		})
	}
}

// pointerDisplay serves a display whose pointer is on the root's screen at
// (0, 0) with no button down, where every client coordinate translates to
// (0, 0).
func pointerDisplay(t *testing.T) (*session, *fakeDisplay) {
	t.Helper()
	d := newFakeDisplay(t, func(r fakeRequest) []byte {
		switch r.major {
		case 38, 40: // QueryPointer, TranslateCoordinates
			reply := fakeReply(nil)
			reply[1] = 1
			return reply
		}
		return nil
	})
	return &session{conn: d.conn, root: 1}, d
}

// xtestEvents lists the XTEST events d received as type and detail pairs.
func xtestEvents(d *fakeDisplay) [][2]byte {
	var events [][2]byte
	for _, r := range d.matching(func(r fakeRequest) bool { return r.major == fakeExtensions["XTEST"] }) {
		events = append(events, [2]byte{r.body[0], r.body[1]})
	}
	return events
}

// TestPointerRejectsMalformedInput proves a pointer input without the values
// its kind needs fails without pressing a button, so no partial gesture
// reaches the application.
func TestPointerRejectsMalformedInput(t *testing.T) {
	for _, test := range []struct {
		in   driver.Input
		want string
	}{
		{driver.Input{Kind: driver.Click}, "pointer action needs coordinates"},
		{driver.Input{Kind: driver.Drag, Points: []int{1, 2}}, "drag needs four coordinates"},
		{driver.Input{Kind: driver.Wheel, Points: []int{1, 2}}, "wheel needs three values"},
		{driver.Input{Kind: "hover", Points: []int{1, 2}}, `unknown input "hover"`},
	} {
		t.Run(string(test.in.Kind), func(t *testing.T) {
			s, d := pointerDisplay(t)
			if err := s.pointer(context.Background(), test.in); err == nil || err.Error() != test.want {
				t.Fatalf("error %v, want %q", err, test.want)
			}
			if events := xtestEvents(d); len(events) != 0 {
				t.Fatalf("sent %v for a malformed input", events)
			}
		})
	}
}

// TestWheelNotches proves a wheel input sends one press and release of
// button 5 per notch down and of button 4 per notch up.
func TestWheelNotches(t *testing.T) {
	for _, test := range []struct {
		notches int
		button  byte
	}{{3, 5}, {-2, 4}} {
		s, d := pointerDisplay(t)
		if err := s.pointer(context.Background(), driver.Input{Kind: driver.Wheel, Points: []int{0, 0, test.notches}}); err != nil {
			t.Fatal(err)
		}
		var want [][2]byte
		for range max(test.notches, -test.notches) {
			want = append(want, [2]byte{xproto.ButtonPress, test.button}, [2]byte{xproto.ButtonRelease, test.button})
		}
		if got := xtestEvents(d); !slices.Equal(got, want) {
			t.Fatalf("%d notches sent %v, want %v", test.notches, got, want)
		}
	}
}

// slowPointerDisplay serves a display whose pointer is on the root's screen
// at (0, 0), whose button state follows the XTEST events it receives, and
// whose every reply takes roundTrip, as on a loaded machine. It returns the
// server time of each button press: the time the press is processed, after
// its XTEST delay and the events before it.
func slowPointerDisplay(t *testing.T, roundTrip time.Duration) (*session, func() []time.Time) {
	t.Helper()
	var (
		mu      sync.Mutex
		mask    uint16
		clock   time.Time
		presses []time.Time
	)
	d := newFakeDisplay(t, func(r fakeRequest) []byte {
		switch r.major {
		case fakeExtensions["XTEST"]:
			mu.Lock()
			defer mu.Unlock()
			// The server sleeps the client for the delay, so later events
			// follow this one.
			clock = later(time.Now(), clock).Add(time.Duration(xgb.Get32(r.body[4:])) * time.Millisecond)
			bit := uint16(1) << (r.body[1] + 7)
			switch r.body[0] {
			case xproto.ButtonPress:
				mask |= bit
				presses = append(presses, clock)
			case xproto.ButtonRelease:
				mask &^= bit
			}
			return nil
		case 43: // GetInputFocus, the round trip of xgb's Check.
			<-time.After(roundTrip)
			return nil
		case 38, 40: // QueryPointer, TranslateCoordinates
			<-time.After(roundTrip)
			mu.Lock()
			defer mu.Unlock()
			data := make([]byte, 24)
			xgb.Put16(data[16:], mask)
			reply := fakeReply(data)
			reply[1] = 1
			return reply
		}
		return nil
	})
	return &session{conn: d.conn, root: 1}, func() []time.Time {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(presses)
	}
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// TestMultiClickGapIgnoresRoundTrips proves the presses of a multi-click
// reach the server clickGap apart however long the client's round trips to
// the server take. The presses were spaced by the acknowledgement round
// trips of each press and release, so on a loaded machine they drifted
// beyond the toolkit's multi-click interval and a double-click in a Swing
// text field only placed the caret.
func TestMultiClickGapIgnoresRoundTrips(t *testing.T) {
	const roundTrip = 40 * time.Millisecond
	for _, count := range []int{2, 3} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			s, presses := slowPointerDisplay(t, roundTrip)
			if err := s.pointer(context.Background(), driver.Input{Kind: driver.Click, Points: []int{0, 0}, Count: count}); err != nil {
				t.Fatal(err)
			}
			times := presses()
			if len(times) != count {
				t.Fatalf("sent %d presses, want %d", len(times), count)
			}
			for i := 1; i < len(times); i++ {
				if gap := times[i].Sub(times[i-1]); gap < clickGap*time.Millisecond || gap >= clickGap*time.Millisecond+roundTrip {
					t.Fatalf("press %d followed press %d by %v in server time, want %d ms", i+1, i, gap, clickGap)
				}
			}
		})
	}
}

// remappingDisplay serves a keymap with one keysym per keycode that holds
// Control_L at keycode 37 and "a" at 38. When the client presses keycode 37,
// Control_L moves to keycode 50 and s sees a keymap change, as when an
// application changes the mapping while a modifier is held.
func remappingDisplay(t *testing.T, s *session) *fakeDisplay {
	t.Helper()
	var mu sync.Mutex
	control := xproto.Keycode(37)
	d := newFakeDisplay(t, func(r fakeRequest) []byte {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.major == fakeExtensions["XTEST"] && r.body[0] == xproto.KeyPress && r.body[1] == 37:
			control = 50
			s.keyboard.epoch.Add(1)
		case r.major == 101: // GetKeyboardMapping
			keysyms := make([]byte, 4*248)
			xgb.Put32(keysyms[4*int(control-8):], 0xffe3)
			xgb.Put32(keysyms[4*(38-8):], 'a')
			reply := fakeReply(append(make([]byte, 24), keysyms...))
			reply[1] = 1
			return reply
		}
		return nil
	})
	s.conn, s.root = d.conn, 1
	return d
}

// TestHeldKeysReleaseTheirKeycodes proves the keys of a chord are released by
// the keycodes that were pressed, although the keymap changed meanwhile.
// Modifiers held during an input use the same release.
func TestHeldKeysReleaseTheirKeycodes(t *testing.T) {
	s := &session{}
	d := remappingDisplay(t, s)
	if err := s.press([]string{"ctrl", "a"}); err != nil {
		t.Fatal(err)
	}
	var released []byte
	for _, r := range d.matching(func(r fakeRequest) bool {
		return r.major == fakeExtensions["XTEST"] && r.body[0] == xproto.KeyRelease
	}) {
		released = append(released, r.body[1])
	}
	if !slices.Equal(released, []byte{38, 37}) {
		t.Fatalf("released keycodes %v, want [38 37]", released)
	}
}

func TestFenceTargets(t *testing.T) {
	for _, test := range []struct {
		name                         string
		recipient, selected, subject xproto.Window
		want                         []xproto.Window
	}{
		{"helper dialog", 30, 10, 10, []xproto.Window{30, 10}},
		{"recipient unknown", 0, 20, 10, []xproto.Window{20, 10}},
		{"selected client received", 20, 20, 10, []xproto.Window{20, 10}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := fenceTargets(test.recipient, test.selected, test.subject); !slices.Equal(got, test.want) {
				t.Fatalf("got %v want %v", got, test.want)
			}
		})
	}
}
