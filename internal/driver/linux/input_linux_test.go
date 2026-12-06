//go:build linux

package linux

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jezek/xgb/xproto"
)

func TestRosierKeyNames(t *testing.T) {
	for name, want := range map[string]uint32{"ctrl": 0xffe3, "Return": 0xff0d, "BackSpace": 0xff08, "Next": 0xff56, "Prior": 0xff55, "period": 46, "comma": 44, "greater": 62, "less": 60, "bracketright": 93, "bracketleft": 91, "question": 63, "F11": 0xffc8, "A": 65, "日": 0x010065e5} {
		got, err := symbol(name)
		if err != nil || got != want {
			t.Fatalf("%s: %#x %v want %#x", name, got, err, want)
		}
	}
	if _, err := symbol("missing-key"); err == nil {
		t.Fatal("unknown key accepted")
	}
}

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
