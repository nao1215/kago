package engine

import (
	"context"
	"image"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

// reacted returns the subject's frame after a late reaction to the input
// before the shot s, or nil when the screen changed since the input or the
// application showed no reaction in time. The frame is admissible and
// copied to the mirror of the approved images, as the shot's first capture
// was.
func (e *execution) reacted(ctx context.Context, r pendingReaction, s spec.Shot, cur *image.RGBA, t *result.Trace) (*image.RGBA, error) {
	if !e.frames.unchangedAfterInput() {
		return nil, nil
	}
	later, err := e.awaitReaction(ctx, r, cur)
	if err != nil || later == nil {
		return nil, err
	}
	if err := e.admissible(s, later, t, true); err != nil {
		return nil, err
	}
	return later, e.images.copy(s.Name, later)
}

// awaitReaction waits, until the end of the input's settling timeout, for
// the frame to change visibly from cur and settle again with the input's
// masks and quiet interval, and returns a fresh capture. On CI a Swing and a
// Qt application selected their text 600 ms after ctrl-a, past the 400 ms
// quiet interval, and the shot compared the frame from before it. It
// returns nil when nothing changed, or nothing settled, in time; the shot
// then fails on cur as before. Only a mismatching shot waits, so a shot that
// matches takes no longer than before.
func (e *execution) awaitReaction(ctx context.Context, r pendingReaction, cur *image.RGBA) (*image.RGBA, error) {
	remaining := time.Until(r.deadline)
	if remaining <= 0 {
		return nil, nil
	}
	if _, err := settle(ctx, e.device.Changes(), e.capture, e.frames.sampled, e.scale.Rectangles(r.masks), r.quiet, remaining, cur, time.Now()); err != nil {
		return nil, ctx.Err()
	}
	return e.capture(driver.WithWitness(ctx))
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
