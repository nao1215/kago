//go:build linux

package x11

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"

	"github.com/nao1215/kago/internal/gui"
)

func TestSizeUsesCallerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ready := time.NewTimer(3100 * time.Millisecond)
	defer ready.Stop()
	resized := false
	err := awaitSize(ctx, 640, 480, func() (*xproto.GetGeometryReply, error) {
		select {
		case <-ready.C:
			resized = true
		default:
		}
		if resized {
			return &xproto.GetGeometryReply{Width: 640, Height: 480}, nil
		}
		return &xproto.GetGeometryReply{Width: 100, Height: 100}, nil
	})
	if err != nil {
		t.Fatalf("size settling stopped at a fixed deadline: %v", err)
	}
	cancel()
	err = awaitSize(ctx, 640, 480, func() (*xproto.GetGeometryReply, error) {
		return &xproto.GetGeometryReply{Width: 100, Height: 100}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "got 100x100, want 640x480") {
		t.Fatal(err)
	}
}

func TestSizeFailureDiagnostic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := awaitSize(ctx, 640, 480, func() (*xproto.GetGeometryReply, error) {
		return &xproto.GetGeometryReply{Width: 640, Height: 666}, nil
	})
	var size *gui.SizeError
	if !errors.As(err, &size) || size.Requested != [2]int{640, 480} || size.Observed != [2]int{640, 666} || size.Hint != "" || size.Fits() != [2]int{640, 666} {
		t.Fatalf("size error lost the sizes: %#v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
}

func TestMinimumSizeHints(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		format               byte
		kind                 xproto.Atom
		flags, width, height uint32
		length               int
		want                 [2]int
	}{
		{"minimum", 32, xproto.AtomWmSizeHints, 16, 640, 666, 72, [2]int{640, 666}},
		{"old hints", 32, xproto.AtomWmSizeHints, 16, 640, 666, 60, [2]int{640, 666}},
		{"unset", 32, xproto.AtomWmSizeHints, 0, 640, 666, 72, [2]int{}},
		{"truncated", 32, xproto.AtomWmSizeHints, 16, 640, 666, 24, [2]int{}},
		{"wrong format", 8, xproto.AtomWmSizeHints, 16, 640, 666, 72, [2]int{}},
		{"wrong type", 32, xproto.AtomString, 16, 640, 666, 72, [2]int{}},
		{"negative", 32, xproto.AtomWmSizeHints, 16, 0xffffffff, 666, 72, [2]int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, 72)
			xgb.Put32(data, tc.flags)
			xgb.Put32(data[20:], tc.width)
			xgb.Put32(data[24:], tc.height)
			got := minimumSize(&xproto.GetPropertyReply{Format: tc.format, Type: tc.kind, Value: data[:tc.length]})
			if got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestImpossibleSizeFailsBeforeWaiting(t *testing.T) {
	geometry := &xproto.GetGeometryReply{Width: 640, Height: 666}
	err := checkMinimum(640, 480, geometry, [2]int{640, 666})
	var size *gui.SizeError
	if !errors.As(err, &size) || size.Requested != [2]int{640, 480} || size.Minimum != [2]int{640, 666} || size.Hint != "WM_NORMAL_HINTS" || size.Fits() != [2]int{640, 666} {
		t.Fatalf("size error lost the minimum: %#v", err)
	}
	for _, size := range [][2]int{{640, 666}, {720, 720}} {
		if err := checkMinimum(size[0], size[1], geometry, [2]int{640, 666}); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkMinimum(640, 480, geometry, [2]int{}); err != nil {
		t.Fatal(err)
	}
}

func TestShrinkToMinimum(t *testing.T) {
	geometry := &xproto.GetGeometryReply{Width: 960, Height: 720}
	minimum := [2]int{420, 320}
	for _, requested := range [][2]int{{419, 720}, {960, 319}} {
		err := checkMinimum(requested[0], requested[1], geometry, minimum)
		var size *gui.SizeError
		if !errors.As(err, &size) || size.Observed != [2]int{960, 720} || size.Requested != requested || size.Minimum != minimum {
			t.Fatalf("shrink to %v: %v", requested, err)
		}
	}
	if err := checkMinimum(420, 320, geometry, minimum); err != nil {
		t.Fatal(err)
	}
}
