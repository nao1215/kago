//go:build linux

package linux

import (
	"context"
	"slices"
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

// TestFailedPressAcknowledgementReleasesTheButton proves a click or drag whose
// injected press is never acknowledged still releases the button, although
// the operation's deadline has passed.
func TestFailedPressAcknowledgementReleasesTheButton(t *testing.T) {
	for _, in := range []driver.Input{{Kind: driver.Click, Points: []int{0, 0}}, {Kind: driver.Drag, Points: []int{0, 0, 0, 0}}} {
		t.Run(string(in.Kind), func(t *testing.T) {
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
			if len(released) != 1 {
				t.Fatalf("sent %d button releases after the failed press, want 1", len(released))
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
			s.keymapEpoch.Add(1)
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
