//go:build linux

package linux

import (
	"context"
	"strings"
	"testing"
	"time"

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
