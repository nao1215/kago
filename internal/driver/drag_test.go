package driver

import (
	"context"
	"errors"
	"image"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

// TestDragPath moves in five equal steps that end at the drag's end, also
// backwards.
func TestDragPath(t *testing.T) {
	for _, c := range []struct {
		p    []int
		want []image.Point
	}{
		{[]int{0, 0, 100, 50}, []image.Point{{20, 10}, {40, 20}, {60, 30}, {80, 40}, {100, 50}}},
		{[]int{100, 50, 0, 0}, []image.Point{{80, 40}, {60, 30}, {40, 20}, {20, 10}, {0, 0}}},
		{[]int{7, 7, 9, 7}, []image.Point{{7, 7}, {7, 7}, {8, 7}, {8, 7}, {9, 7}}},
	} {
		if got := DragPath(c.p); !reflect.DeepEqual(got, c.want) {
			t.Errorf("DragPath(%v) = %v, want %v", c.p, got, c.want)
		}
	}
}

// TestAwaitDrawn returns once the repaint count stayed the same for the
// quiet interval, counted from the last repaint, and at the latest after
// releaseWait for a screen that keeps changing.
func TestAwaitDrawn(t *testing.T) {
	var repaints atomic.Uint64
	start := time.Now()
	if err := AwaitDrawn(context.Background(), time.Millisecond, repaints.Load); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < releaseQuiet || elapsed >= releaseWait {
		t.Fatalf("a still screen ended the wait after %v, want %v to %v", elapsed, releaseQuiet, releaseWait)
	}
	stop := make(chan struct{})
	defer close(stop)
	// One repaint 60 ms in restarts the quiet interval there.
	go func() {
		select {
		case <-time.After(60 * time.Millisecond):
			repaints.Add(1)
		case <-stop:
		}
	}()
	start = time.Now()
	if err := AwaitDrawn(context.Background(), time.Millisecond, repaints.Load); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 60*time.Millisecond+releaseQuiet {
		t.Fatalf("the wait ended %v after it began, before the quiet interval after the repaint at 60 ms", elapsed)
	}
	busy := func() uint64 { return repaints.Add(1) }
	start = time.Now()
	if err := AwaitDrawn(context.Background(), time.Millisecond, busy); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < releaseWait || elapsed > releaseWait+500*time.Millisecond {
		t.Fatalf("a screen that keeps changing ended the wait after %v, want about %v", elapsed, releaseWait)
	}
}

// TestAwaitDrawnEndsWithItsContext returns the context's error when the
// context ends first.
func TestAwaitDrawnEndsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	busy := func() uint64 { return uint64(time.Now().UnixNano()) }
	if err := AwaitDrawn(ctx, time.Millisecond, busy); !errors.Is(err, context.Canceled) {
		t.Fatalf("AwaitDrawn after cancel returned %v, want context.Canceled", err)
	}
}
