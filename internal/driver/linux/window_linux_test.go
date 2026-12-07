//go:build linux

package linux

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"

	"github.com/nao1215/kago/internal/driver"
)

func noRequest() error { return nil }

func TestClientSelection(t *testing.T) {
	for _, test := range []struct {
		name    string
		clients []clientWindow
		current xproto.Window
		exists  bool
		want    xproto.Window
	}{
		{"initial", []clientWindow{{id: 10}, {id: 40}}, 0, false, 10},
		{"new client stacked above subject", []clientWindow{{id: 10}, {id: 40}}, 10, true, 10},
		{"subject unmapped", []clientWindow{{id: 40}}, 10, true, 10},
		{"subject destroyed", []clientWindow{{id: 40}}, 10, false, 40},
		{"no replacement", nil, 10, false, 0},
		{"popup only", []clientWindow{{id: 30, override: true}}, 0, false, 0},
		{"popup before main", []clientWindow{{id: 30, override: true}, {id: 40}}, 0, false, 40},
		// The subject 10 was reparented into wrapper 50; an older client 20 stacks below it.
		{"subject wrapped", preferClient([]clientWindow{{id: 20}, {id: 50}}, 50), 10, false, 50},
		{"subject wrapped into an unlisted window", preferClient([]clientWindow{{id: 20}}, 50), 10, false, 20},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := chooseClient(test.clients, test.current, test.exists); got != test.want {
				t.Fatalf("got %d want %d", got, test.want)
			}
		})
	}
}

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
	var size *driver.SizeError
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
	var size *driver.SizeError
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
