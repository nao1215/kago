package engine

import (
	"context"
	"errors"
	"fmt"
	"image"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/spec"
)

func waitDuration(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// WaitStable requires unchanged visible pixels for quiet, inspecting each received notification.
func WaitStable(ctx context.Context, changes <-chan struct{}, capture func(context.Context) (*image.RGBA, error), masks [][]int, quiet, timeout time.Duration) error {
	_, err := settle(ctx, changes, capture, masks, quiet, timeout, nil, time.Now())
	return err
}

func settle(ctx context.Context, changes <-chan struct{}, capture func(context.Context) (*image.RGBA, error), masks [][]int, quiet, timeout time.Duration, previous *image.RGBA, last time.Time) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if previous == nil {
		var err error
		previous, err = capture(ctx)
		if err != nil {
			return last, err
		}
	}
	quietClock := time.NewTimer(quiet)
	defer quietClock.Stop()
	inspect := func() (bool, error) {
		current, err := capture(ctx)
		if err != nil {
			return false, err
		}
		captured := time.Now()
		// A resize is a visible change: compositors may adjust a new window before it settles.
		if previous.Rect.Size() != current.Rect.Size() {
			last, previous = captured, current
			return true, nil
		}
		result, err := Compare(previous, current, masks, 0, 0)
		if err == nil && !result.Match {
			last = captured
		}
		previous = current
		return !result.Match, err
	}
	for {
		select {
		case <-ctx.Done():
			return last, fmt.Errorf("stable: %w", ctx.Err())
		case _, ok := <-changes:
			if !ok {
				return last, fmt.Errorf("driver notification stream closed")
			}
			// Delaying this capture can miss a frame that changes and changes back.
			changed, err := inspect()
			if err != nil {
				return last, err
			}
			if changed {
				quietClock.Reset(quiet)
			}
		case <-quietClock.C:
			// Inspect once more so damage queued at the deadline cannot hide a visible change.
			changed, err := inspect()
			if err != nil {
				return last, err
			}
			if !changed {
				return last, nil
			}
			quietClock.Reset(quiet)
		}
	}
}

func (e *execution) wait(ctx context.Context, w spec.Wait, t *Trace) error {
	c := w.Condition()
	t.Reason = reason(c)
	switch c {
	case spec.ConditionStable:
		return e.stable(ctx, w.Settle())
	case spec.ConditionFile:
		p, err := e.resolveProbe(w.Probe())
		if err != nil {
			return err
		}
		_, err = waitFile(ctx, p)
		return err
	case spec.ConditionScreen:
		return e.awaitScreen(ctx, w, nil)
	default:
		return waitDuration(ctx, w.Delay.Or(0))
	}
}

// reason labels the condition in the trace.
func reason(c spec.Condition) string {
	switch c {
	case spec.ConditionFile:
		return "file"
	case spec.ConditionScreen:
		return "approved image"
	case spec.ConditionDelay:
		return "explicit wait"
	default:
		return "stable"
	}
}

func (e *execution) stable(ctx context.Context, s spec.Settle) error {
	var last *image.RGBA
	err := WaitStable(ctx, e.device.Changes(), func(ctx context.Context) (*image.RGBA, error) {
		frame, err := e.device.Capture(ctx)
		if err == nil {
			last = frame
		}
		return frame, err
	}, s.Masks, s.Quiet, s.Timeout)
	if err != nil && last != nil {
		var path string
		if writeErr := e.artifact("unstable-actual.png", last, &path); writeErr != nil {
			return errors.Join(err, writeErr)
		}
		return fmt.Errorf("%w; last frame: %s", err, path)
	}
	return err
}

// awaitPaint waits, up to the settling timeout, until the selected window shows
// a frame that is not uniform. An unpainted window
// produces no damage, so the quiet interval alone would accept it as settled;
// GTK's GL renderer can take over a second for its first frame with a cold
// shader cache, and a newly activated dialog can show only its background
// before its widgets. A window that stays blank is left to the shot blank guard
// and allow_blank.
func (e *execution) awaitPaint(ctx context.Context) error {
	wait, cancel := context.WithTimeout(ctx, e.settling.Timeout)
	defer cancel()
	for {
		frame, err := e.device.Capture(wait)
		if err != nil {
			if ctx.Err() == nil && wait.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
				return nil
			}
			return err
		}
		if !BlankFrame(frame) {
			return nil
		}
		select {
		case <-wait.Done():
			return ctx.Err()
		case _, ok := <-e.device.Changes():
			if !ok {
				return fmt.Errorf("driver notification stream closed")
			}
		}
	}
}

// activationRounds bounds how often settling after input starts again because
// the window manager activated another client meanwhile.
const activationRounds = 3

// settleAfterInput waits until the application has read the delivered input,
// then for the settling quiet interval, so the interval starts after the
// application could react: a busy application read a click later than the
// quiet interval on CI and the shot showed the frame from before it. When the
// active client changed meanwhile, such as a dialog opening or closing, it
// fences and settles again, because toolkits repaint the active and inactive
// state only after reading the focus change.
func (e *execution) settleAfterInput(ctx context.Context, rule spec.Settle) error {
	fence, ok := e.device.(driver.InputFence)
	if !ok {
		return e.stable(ctx, rule)
	}
	for round := 1; ; round++ {
		active := fence.ActiveClient()
		read, cancel := context.WithTimeout(ctx, rule.Timeout)
		err := fence.AwaitInputRead(read)
		cancel()
		if err != nil {
			return err
		}
		if err := e.stable(ctx, rule); err != nil {
			return err
		}
		if round == activationRounds || fence.ActiveClient() == active {
			return nil
		}
	}
}
