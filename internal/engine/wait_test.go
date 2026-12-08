package engine

import (
	"context"
	"errors"
	"fmt"
	"image"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestMaskedStableContinuousDamage(t *testing.T) {
	for _, visible := range []bool{false, true} {
		t.Run(fmt.Sprint(visible), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			changes := make(chan struct{}, 1)
			go func() {
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						select {
						case changes <- struct{}{}:
						default:
						}
					}
				}
			}()
			captures := 0
			capture := func(context.Context) (*image.RGBA, error) {
				captures++
				frame := image.NewRGBA(image.Rect(0, 0, 2, 1))
				offset := 0
				if visible {
					offset = 4
				}
				// #nosec G115 -- Modulo two is always zero or one.
				frame.Pix[offset] = byte(captures % 2)
				return frame, nil
			}
			err := waitStable(ctx, changes, capture, [][]int{{0, 0, 1, 1}}, 40*time.Millisecond, 160*time.Millisecond)
			if visible != errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("visible=%v err=%v", visible, err)
			}
			if !visible && err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestMaskedStableErrors(t *testing.T) {
	boom := errors.New("capture failed")
	capture := func(context.Context) (*image.RGBA, error) { return nil, boom }
	if err := waitStable(context.Background(), nil, capture, nil, time.Millisecond, time.Second); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	changes := make(chan struct{})
	close(changes)
	capture = func(context.Context) (*image.RGBA, error) { return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil }
	if err := waitStable(context.Background(), changes, capture, nil, time.Second, time.Second); err == nil {
		t.Fatal("closed stream accepted")
	}
}

func TestStableIgnoresIdenticalDamage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changes := make(chan struct{}, 1)
	go func() {
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				select {
				case changes <- struct{}{}:
				default:
				}
			}
		}
	}()
	var calls atomic.Int32
	capture := func(context.Context) (*image.RGBA, error) {
		calls.Add(1)
		return image.NewRGBA(image.Rect(0, 0, 2, 2)), nil
	}
	start := time.Now()
	if err := waitStable(ctx, changes, capture, nil, 30*time.Millisecond, 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if calls.Load() < 2 {
		t.Fatal("quiet deadline did not verify the frame")
	}
	// Damage that leaves the frame alike neither resets nor ends the quiet interval.
	if elapsed := time.Since(start); elapsed < 30*time.Millisecond {
		t.Fatalf("returned after %s, before the 30ms quiet interval", elapsed)
	}
}
func TestStableResetsForVisibleChange(t *testing.T) {
	changes := make(chan struct{}, 1)
	var value atomic.Uint32
	timer := time.AfterFunc(20*time.Millisecond, func() { value.Store(255); changes <- struct{}{} })
	defer timer.Stop()
	capture := func(context.Context) (*image.RGBA, error) {
		frame := image.NewRGBA(image.Rect(0, 0, 1, 1))
		frame.Pix[0] = byte(value.Load() & 255)
		return frame, nil
	}
	start := time.Now()
	if err := waitStable(context.Background(), changes, capture, nil, 50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 70*time.Millisecond {
		t.Fatal("quiet interval did not restart")
	}
}

func TestStableObservesShortLivedFrames(t *testing.T) {
	changes := make(chan struct{}, 2)
	var value atomic.Uint32
	var observed atomic.Bool
	restored := make(chan time.Time, 1)
	started := false
	capture := func(context.Context) (*image.RGBA, error) {
		if !started {
			started = true
			time.AfterFunc(20*time.Millisecond, func() {
				value.Store(255)
				changes <- struct{}{}
				time.AfterFunc(20*time.Millisecond, func() {
					value.Store(0)
					restored <- time.Now()
					changes <- struct{}{}
				})
			})
		}
		frame := image.NewRGBA(image.Rect(0, 0, 1, 1))
		frame.Pix[0] = byte(value.Load() & 255)
		if frame.Pix[0] != 0 {
			observed.Store(true)
		}
		return frame, nil
	}
	quiet := 150 * time.Millisecond
	if err := waitStable(context.Background(), changes, capture, nil, quiet, time.Second); err != nil {
		t.Fatal(err)
	}
	if !observed.Load() {
		t.Fatal("damage sampling skipped the animation frame")
	}
	if time.Since(<-restored) < quiet {
		t.Fatal("quiet interval included animation")
	}
}

func TestStableTreatsResizeAsChange(t *testing.T) {
	changes := make(chan struct{}, 1)
	changes <- struct{}{}
	calls := 0
	capture := func(context.Context) (*image.RGBA, error) {
		calls++
		n := 1
		if calls == 1 {
			n = 2
		}
		return image.NewRGBA(image.Rect(0, 0, n, n)), nil
	}
	if err := waitStable(context.Background(), changes, capture, nil, 20*time.Millisecond, time.Minute); err != nil {
		t.Fatal(err)
	}
	// Initial frame, the resized frame after the notification, and the quiet confirmation.
	if calls < 3 {
		t.Fatalf("settled after %d captures", calls)
	}
}

// TestWatchFrames pins the shared loop: capture and judge errors end it as
// they are, a closed stream ends it with errDriverStopped, and expiry goes
// through expired, also when it cut a capture short.
func TestWatchFrames(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 1, 1))
	capture := func(context.Context) (*image.RGBA, error) { return frame, nil }
	never := func(*image.RGBA, bool) (bool, error) { return false, nil }
	closed := make(chan struct{})
	close(closed)
	if err := watchFrames(context.Background(), frameWatch{changes: closed, capture: capture, first: true, judge: never}); !errors.Is(err, errDriverStopped) {
		t.Fatal("closed stream:", err)
	}
	broken := errors.New("capture failed")
	failing := func(context.Context) (*image.RGBA, error) { return nil, broken }
	if err := watchFrames(context.Background(), frameWatch{changes: make(chan struct{}), capture: failing, first: true, judge: never}); !errors.Is(err, broken) {
		t.Fatal("capture error:", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	expired := errors.New("expired")
	if err := watchFrames(ctx, frameWatch{changes: make(chan struct{}), capture: capture, judge: never, expired: func(error) error { return expired }}); !errors.Is(err, expired) {
		t.Fatal("expiry:", err)
	}
	cut := func(ctx context.Context) (*image.RGBA, error) {
		return nil, fmt.Errorf("render abandoned: %w", ctx.Err())
	}
	if err := watchFrames(ctx, frameWatch{changes: make(chan struct{}), capture: cut, first: true, judge: never, expired: func(error) error { return expired }}); !errors.Is(err, expired) {
		t.Fatal("a capture the deadline cut short:", err)
	}
	if err := watchFrames(ctx, frameWatch{changes: make(chan struct{}), capture: failing, first: true, judge: never, expired: func(error) error { return expired }}); !errors.Is(err, broken) {
		t.Fatal("a capture failure after the deadline taken for expiry:", err)
	}
	wake := make(chan time.Time, 1)
	wake <- time.Now()
	var woke []bool
	err := watchFrames(context.Background(), frameWatch{changes: make(chan struct{}), capture: capture, first: true, wake: wake, judge: func(_ *image.RGBA, w bool) (bool, error) {
		woke = append(woke, w)
		return w, nil
	}})
	if err != nil || !reflect.DeepEqual(woke, []bool{false, true}) {
		t.Fatal("wake:", woke, err)
	}
}

// waitStable settles from a first frame, as execution.stable does.
func waitStable(ctx context.Context, changes <-chan struct{}, capture func(context.Context) (*image.RGBA, error), masks [][]int, quiet, timeout time.Duration) error {
	_, err := settle(ctx, changes, capture, masks, quiet, timeout, nil, time.Now())
	return err
}
