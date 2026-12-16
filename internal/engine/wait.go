package engine

import (
	"context"
	"errors"
	"fmt"
	"image"
	"time"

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

// errDriverStopped reports that the driver closed its change notifications.
var errDriverStopped = errors.New("driver notification stream closed")

// frameWatch is one wait on captured frames: judge sees a frame captured
// after each change notification, and after each wake, until it reports done.
type frameWatch struct {
	// changes is the driver's change notification stream.
	changes <-chan struct{}
	// capture returns the current frame.
	capture func(context.Context) (*image.RGBA, error)
	// first judges a frame captured before the first notification.
	first bool
	// wake, when not nil, makes judge see a frame without a notification.
	wake <-chan time.Time
	// judge reports whether the wait is over; woke tells a wake from a notification.
	judge func(frame *image.RGBA, woke bool) (bool, error)
	// expired returns the error for ctx ending first.
	expired func(error) error
}

// watchFrames is the engine's one loop of capturing, judging and waiting for
// a change: capture and judge errors end it as they are, except a capture
// that the wait's own end cut short, which ends it through expired as a
// wait between captures would; a closed change stream ends it with
// errDriverStopped.
func watchFrames(ctx context.Context, w frameWatch) error {
	look := w.first
	woke := false
	for {
		if look {
			frame, err := w.capture(ctx)
			if err != nil && w.expired != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				return w.expired(ctx.Err())
			}
			if err != nil {
				return err
			}
			if done, err := w.judge(frame, woke); err != nil || done {
				return err
			}
		}
		look = true
		select {
		case <-ctx.Done():
			return w.expired(ctx.Err())
		case _, ok := <-w.changes:
			if !ok {
				return errDriverStopped
			}
			woke = false
		case <-w.wake:
			woke = true
		}
	}
}

// settle waits until the frame stays unchanged for quiet and returns when it
// last visibly changed (its pixels or its size). With previous, the frame captured before an input delivered at
// last, it first waits, until the timeout, for a frame that differs from it:
// a quiet interval before the application's first reaction to the input does
// not end the wait. watched, when not nil, is the driver's
// driver.FrameWatcher count: without masks, a frame equal to the one before
// it still counts as changed when the driver's samples saw a change since
// that frame, because the frame can change and change back between two
// captures; it is not taken for the first reaction to the input. Masks
// leave it unused: the driver's samples cover the masked areas too.
func settle(ctx context.Context, changes <-chan struct{}, capture func(context.Context) (*image.RGBA, error), watched func() (uint64, bool), masks [][]int, quiet, timeout time.Duration, previous *image.RGBA, last time.Time) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if len(masks) > 0 {
		watched = nil
	}
	sampled := sampledChanges(watched)
	if previous != nil {
		sampled()
	}
	quietClock := time.NewTimer(quiet)
	defer quietClock.Stop()
	// The quiet interval starts once the first frame is in hand.
	first := previous == nil
	if first {
		quietClock.Stop()
	}
	input := last
	unchanged := func() bool { return !first && !last.After(input) }
	err := watchFrames(ctx, frameWatch{changes: changes, capture: capture, first: first, wake: quietClock.C, expired: func(err error) error {
		if unchanged() {
			return fmt.Errorf("no visible change after input within %s: %w", timeout, err)
		}
		return fmt.Errorf("stable: %w", err)
	}, judge: func(current *image.RGBA, woke bool) (bool, error) {
		captured := time.Now()
		// Read after the capture, the count covers every sample up to it.
		seen := sampled()
		if previous == nil {
			previous = current
			quietClock.Reset(quiet)
			return false, nil
		}
		// A notification's frame is captured at once: delaying it can miss a
		// frame that changes and changes back. A wake captures once more so
		// damage queued at the deadline cannot hide a visible change.
		// A resize is a visible change: compositors may adjust a new window before it settles.
		visible := true
		if previous.Rect.Size() == current.Rect.Size() {
			result, err := compare(previous, current, masks, 0, 0)
			if err != nil {
				return false, err
			}
			visible = !result.Match
		}
		// The count can move without a visible change, as after a long gap
		// between samples: it keeps the frame from settling, but only pixels
		// show the first reaction to the input and the last change, where a
		// measurement ends. A capture stalled for 270 ms on a macOS runner
		// moved the count twice after the redraw, and the measurement ran
		// 600 ms past it.
		changed := visible || seen && !unchanged()
		previous = current
		if visible {
			last = captured
		}
		if changed {
			quietClock.Reset(quiet)
		}
		if woke && !changed && unchanged() {
			// Still waiting for the first reaction to the input; the wake
			// keeps capturing in case a change came without a notification.
			quietClock.Reset(quiet)
			return false, nil
		}
		return woke && !changed, nil
	}})
	return last, err
}

// sampledChanges returns a function that reports whether watched counted a
// change since its last call; the first call only takes the count. It
// always reports false without a count.
func sampledChanges(watched func() (uint64, bool)) func() bool {
	var seen uint64
	counted := false
	return func() bool {
		if watched == nil {
			return false
		}
		n, ok := watched()
		if !ok {
			return false
		}
		moved := counted && n != seen
		seen, counted = n, true
		return moved
	}
}

func (e *execution) wait(ctx context.Context, w spec.Wait, t *Trace) error {
	c := w.Condition()
	t.Reason = reason(c)
	switch c {
	case spec.ConditionPixels:
		return e.stable(ctx, w.Settle(e.settling))
	case spec.ConditionFile:
		p, err := e.resolveProbe(w.Probe())
		if err != nil {
			return err
		}
		if err := e.fenceInput(ctx, p.Timeout); err != nil {
			return err
		}
		_, err = waitFile(ctx, e.work, p)
		return err
	case spec.ConditionOutput:
		return e.waitOutput(ctx, w)
	case spec.ConditionScreen:
		if rule, ok := e.approvalSettle(w); ok {
			return e.settleForApproval(ctx, rule)
		}
		_, err := e.awaitScreen(ctx, w, nil)
		return err
	default:
		return waitDuration(ctx, w.Delay.Or(0))
	}
}

// settleForApproval is the settling approvalSettle returns: input sent
// without settling is fenced first, so the quiet interval cannot end before
// the application read it and the later shot approve the frame from before
// it. The fence and the settling share the rule's timeout.
func (e *execution) settleForApproval(ctx context.Context, rule spec.Settle) error {
	deadline := time.Now().Add(rule.Timeout)
	if err := e.fenceInput(ctx, rule.Timeout); err != nil {
		return fmt.Errorf("wait.screen: %w", err)
	}
	rule.Timeout = time.Until(deadline)
	return e.stable(ctx, rule)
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
	case spec.ConditionOutput:
		return "application output"
	default:
		return "stable"
	}
}

func (e *execution) stable(ctx context.Context, s spec.Settle) error {
	var last *image.RGBA
	_, err := settle(ctx, e.device.Changes(), func(ctx context.Context) (*image.RGBA, error) {
		frame, err := e.device.Capture(ctx)
		if err == nil {
			last = frame
		}
		return frame, err
	}, e.device.FrameChanges, e.scale.Rectangles(s.Masks), s.Quiet, s.Timeout, nil, time.Now())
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
	err := watchFrames(wait, frameWatch{changes: e.device.Changes(), capture: e.device.Capture, first: true, expired: func(error) error {
		return ctx.Err()
	}, judge: func(frame *image.RGBA, _ bool) (bool, error) {
		return !BlankFrame(frame), nil
	}})
	if err != nil && ctx.Err() == nil && wait.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	return err
}

// settleAfterInput waits until the application has read the delivered input,
// then for the settling quiet interval, so the interval starts after the
// application could react: a busy application read a click later than the
// quiet interval on CI and the shot showed the frame from before it. When the
// active client changed meanwhile, such as a dialog opening or closing, it
// fences and settles again, because toolkits repaint the active and inactive
// state only after reading the focus change. Every round shares the settling
// timeout, so an activation that keeps changing fails the settling at its
// timeout. The bound covers the fences and the quiet intervals; an
// activation query that blocks past it is not cut short, but its result
// cannot pass for settled.
func (e *execution) settleAfterInput(ctx context.Context, rule spec.Settle) error {
	ctx, cancel := context.WithTimeout(ctx, rule.Timeout)
	defer cancel()
	for {
		active := e.device.ActiveClient()
		if err := e.device.AwaitInputRead(ctx); err != nil {
			return err
		}
		e.unread = false
		if err := e.stable(ctx, rule); err != nil {
			return err
		}
		if e.device.ActiveClient() != active {
			continue
		}
		if err := ended(ctx); err != nil {
			return fmt.Errorf("stable: %w", err)
		}
		return nil
	}
}

// ended returns ctx's error, or context.DeadlineExceeded once its deadline
// passed: the context records the deadline only when its timer runs, a
// moment after the deadline.
func ended(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}
