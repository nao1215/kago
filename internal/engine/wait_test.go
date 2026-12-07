package engine

import (
	"context"
	"errors"
	"fmt"
	"image"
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
			err := WaitStable(ctx, changes, capture, [][]int{{0, 0, 1, 1}}, 40*time.Millisecond, 160*time.Millisecond)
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
	if err := WaitStable(context.Background(), nil, capture, nil, time.Millisecond, time.Second); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	changes := make(chan struct{})
	close(changes)
	capture = func(context.Context) (*image.RGBA, error) { return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil }
	if err := WaitStable(context.Background(), changes, capture, nil, time.Second, time.Second); err == nil {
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
	if err := WaitStable(ctx, changes, capture, nil, 30*time.Millisecond, 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if calls.Load() < 2 {
		t.Fatal("quiet deadline did not verify the frame")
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
	if err := WaitStable(context.Background(), changes, capture, nil, 50*time.Millisecond, time.Second); err != nil {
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
	if err := WaitStable(context.Background(), changes, capture, nil, quiet, time.Second); err != nil {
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
	if err := WaitStable(context.Background(), changes, capture, nil, 20*time.Millisecond, time.Minute); err != nil {
		t.Fatal(err)
	}
	// Initial frame, the resized frame after the notification, and the quiet confirmation.
	if calls < 3 {
		t.Fatalf("settled after %d captures", calls)
	}
}
