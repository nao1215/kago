//go:build linux

package linux

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jezek/xgb/xproto"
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
