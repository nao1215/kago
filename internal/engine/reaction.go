package engine

import (
	"context"
	"errors"
	"image"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

// reacted returns the subject's frame after a late reaction to the input
// before the shot s, with its stamp, or nil when the screen had changed since
// the input when cur, stamped captured, was taken, or the application showed no reaction in time. The frame is
// admissible and copied to the mirror of the approved images, as the shot's
// first capture was.
func (e *execution) reacted(ctx context.Context, r pendingReaction, s spec.Shot, cur *image.RGBA, captured frameStamp, t *result.Trace) (*image.RGBA, frameStamp, error) {
	// The stamp of cur, not the count now: a sampler that saw the reaction
	// while the shot compared cur must not keep the shot from waiting for it.
	if !e.frames.unchangedAt(captured) {
		return nil, frameStamp{}, nil
	}
	later, captured, err := e.awaitReaction(ctx, r, cur, t)
	if err != nil || later == nil {
		return nil, frameStamp{}, err
	}
	if err := e.admissible(s, later, t, true); err != nil {
		return nil, frameStamp{}, err
	}
	return later, captured, e.images.copy(s.Name, later)
}

// awaitReaction waits, until the end of the input's settling timeout, for
// the frame to change visibly from cur and settle again with the input's
// masks and quiet interval, then for app.idle, and returns a fresh capture
// and its stamp. On CI a Swing and a Qt application selected their text
// 600 ms after ctrl-a, past the 400 ms quiet interval, and the shot compared
// the frame from before it. It returns nil when the settling timeout ends
// first; the shot then fails on cur as before. Every other error, and the
// end of ctx, is returned. Only a mismatching shot waits, so a shot that
// matches takes no longer than before.
func (e *execution) awaitReaction(ctx context.Context, r pendingReaction, cur *image.RGBA, t *result.Trace) (*image.RGBA, frameStamp, error) {
	wait, cancel := context.WithDeadline(ctx, r.deadline)
	defer cancel()
	// expired tells the end of the reaction's time, after which the shot
	// fails as it would have, from the end of ctx and from other errors.
	expired := func(err error) (bool, error) {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		// Only the end of the reaction's own time is no reaction; a shorter
		// timeout, such as a capture's or app.idle's, fails the shot.
		over := !time.Now().Before(r.deadline)
		if err == nil && over {
			return true, nil
		}
		if errors.Is(err, context.DeadlineExceeded) && over {
			return true, nil
		}
		return false, err
	}
	_, err := settle(wait, e.device.Changes(), e.capture, e.frames.sampled, e.scale.Rectangles(r.masks), r.quiet, time.Until(r.deadline), cur, time.Now())
	if timedOut, err := expired(err); timedOut || err != nil {
		return nil, frameStamp{}, err
	}
	if timedOut, err := expired(e.awaitIdle(wait, t)); timedOut || err != nil {
		return nil, frameStamp{}, err
	}
	later, err := e.capture(driver.WithWitness(ctx))
	if err != nil {
		return nil, frameStamp{}, err
	}
	return later, e.frames.stamp(), nil
}

// pendingReaction is how a subject shot right after an input waits for an
// application that shows its reaction after the settling quiet interval:
// with the input's settling masks and quiet interval, until the end of the
// input's settling timeout.
type pendingReaction struct {
	masks    [][]int
	quiet    time.Duration
	deadline time.Time
}
