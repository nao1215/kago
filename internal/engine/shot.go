package engine

import (
	"context"
	"fmt"
	"image"
	"slices"
	"time"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/frame"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

// admissible checks subject captures against the last requested size.
// An active client has its own dimensions. Both must paint unless allowed blank.
func (e *execution) admissible(s spec.Shot, cur *image.RGBA, t *result.Trace, subject bool) error {
	if want := e.deviceSize(); subject && cur.Rect.Size() != want {
		if err := e.evidence.save(evidenceBase(s, t)+"-actual.png", cur, &t.Actual); err != nil {
			return err
		}
		source := "app.size"
		if e.frames.size != [2]int(e.app.Size) {
			source = "resize"
		}
		if scale := e.scale.Or(); scale != driver.Unscaled {
			return diag.WindowSize.Errorf("%s %s: the application window is %dx%d device pixels, %s %dx%d is %dx%d at the display's %d%% scale; the application resized itself", captureKey(t.Step), s.Name, cur.Rect.Dx(), cur.Rect.Dy(), source, e.frames.size[0], e.frames.size[1], want.X, want.Y, scale)
		}
		return diag.WindowSize.Errorf("%s %s: the application window is %dx%d, %s is %dx%d; the application resized itself; set %s to [%d, %d] if that size is intended", captureKey(t.Step), s.Name, cur.Rect.Dx(), cur.Rect.Dy(), source, e.frames.size[0], e.frames.size[1], source, cur.Rect.Dx(), cur.Rect.Dy())
	}
	if !s.AllowBlank && frame.Blank(cur) {
		if err := e.evidence.save(evidenceBase(s, t)+"-actual.png", cur, &t.Actual); err != nil {
			return err
		}
		return diag.BlankCapture.Errorf("%s %s is uniform; inspect %s", captureKey(t.Step), s.Name, t.Actual)
	}
	return nil
}

// deviceSize is the current subject size in captured pixels.
func (e *execution) deviceSize() image.Point {
	return image.Pt(e.scale.Length(e.frames.size[0]), e.scale.Length(e.frames.size[1]))
}

// shot checks a checkpoint against its baseline or approves it. With
// reaction, the settling of the subject input right before it, a capture
// that differs from the baseline while the screen has not changed since the
// input waits for the application's late reaction (see awaitReaction) and
// is compared once more.
func (e *execution) shot(ctx context.Context, s spec.Shot, t *result.Trace, subject bool, reaction *pendingReaction) error {
	cur, err := e.checkpointFrame(ctx, s, t)
	if err != nil {
		return err
	}
	captured := e.frames.stamp()
	e.images.use(s.Name)
	if err := e.images.copy(s.Name, cur); err != nil {
		return err
	}
	if e.images.update {
		if err := e.images.approve(s.Name, cur); err != nil {
			return err
		}
		e.retain(s.Name, cur)
		if e.options.KeepShots {
			return e.evidence.save(s.Name+"-actual.png", cur, &t.Actual)
		}
		return nil
	}
	old, loadErr := e.images.load(s.Name)
	if loadErr == nil && !s.AllowBlank && frame.Blank(old) {
		if err := e.evidence.save(s.Name+"-actual.png", cur, &t.Actual); err != nil {
			return err
		}
		if err := e.evidence.save(s.Name+"-approved.png", old, &t.Approved); err != nil {
			return err
		}
		return diag.BlankCapture.Errorf("approved shot %s is uniform or entirely transparent; review and replace the baseline", s.Name)
	}
	channel, percent := spec.Thresholds(e.suite.Threshold, s.Threshold)
	var comparison frame.Comparison
	var compareErr error
	if loadErr == nil {
		comparison, compareErr = frame.Compare(old, cur, e.scale.Rectangles(s.Masks.Ints()), channel, percent)
	}
	if loadErr == nil && compareErr == nil && !comparison.Match && subject && reaction != nil {
		later, stamp, err := e.reacted(ctx, *reaction, s, cur, captured, t)
		if err != nil {
			return err
		}
		if later != nil {
			cur, captured = later, stamp
			comparison, compareErr = frame.Compare(old, cur, e.scale.Rectangles(s.Masks.Ints()), channel, percent)
		}
	}
	if loadErr == nil && compareErr == nil && comparison.Match {
		if subject {
			e.frames.settled(captured)
		}
		e.retain(s.Name, cur)
		if e.options.KeepShots {
			return e.evidence.save(s.Name+"-actual.png", cur, &t.Actual)
		}
		return nil
	}
	if loadErr != nil {
		compareErr = fmt.Errorf("baseline %s: %w", s.Name, loadErr)
	}
	return e.mismatch(s, cur, old, comparison, compareErr, channel, percent, t)
}

// evidenceBase keeps a same_as failure from overwriting its shot's
// --keep-shots copy. A capture name cannot start with an underscore.
func evidenceBase(s spec.Shot, t *result.Trace) string {
	if t.Step.SameAs != "" {
		return "_same_as-" + s.Name
	}
	return s.Name
}

// mismatch saves the actual and approved or reference images and returns the
// assertion: failed, the comparison's error, otherwise the changed share.
func (e *execution) mismatch(s spec.Shot, cur, old *image.RGBA, comparison frame.Comparison, failed error, channel int, percent float64, t *result.Trace) error {
	base := evidenceBase(s, t)
	role, path := "approved", &t.Approved
	if t.Step.SameAs != "" {
		role, path = "reference", &t.Reference
	}
	if err := e.evidence.save(base+"-actual.png", cur, &t.Actual); err != nil {
		return err
	}
	if old != nil {
		if err := e.evidence.save(base+"-"+role+".png", old, path); err != nil {
			return err
		}
		if err := e.evidence.save(base+"-diff.png", frame.Difference(old, cur, e.scale.Rectangles(s.Masks.Ints()), channel), &t.Diff); err != nil {
			return err
		}
	}
	if failed != nil {
		return assertion{failed.Error()}
	}
	t.ChangedPercent, t.ThresholdPercent = &comparison.Percent, &percent
	changed, limit := percentPair(comparison.Percent, percent)
	return assertion{fmt.Sprintf("%s: %s%% changed exceeds %s%%", s.Name, changed, limit)}
}

// awaitScreen waits until the capture matches the approved image of the shot
// wait.screen names, under that shot's masks and threshold, and keeps matching
// for the wait's stable_for; it returns when that last match began. With
// before, the image must not match before the input. A capture of another
// size than the approved image has not matched yet, as a window that is
// still resizing; an unreadable baseline or an invalid comparison fails at once.
func (e *execution) awaitScreen(ctx context.Context, u spec.Wait, before *image.RGBA) (time.Time, error) {
	e.images.use(u.Screen)
	checkpoint := e.checkpoint(u.Screen)
	old, err := e.images.load(u.Screen)
	if err != nil {
		return time.Time{}, assertion{err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, u.ScreenDeadline())
	defer cancel()
	channel, percent := spec.Thresholds(e.suite.Threshold, checkpoint.Threshold)
	masks := checkpoint.Masks.Ints()
	if err := frame.CheckComparison(channel, percent, masks); err != nil {
		return time.Time{}, err
	}
	masks = e.scale.Rectangles(masks)
	matches := func(cur *image.RGBA) (bool, error) {
		if cur.Rect.Size() != old.Rect.Size() {
			return false, nil
		}
		comparison, err := frame.Compare(old, cur, masks, channel, percent)
		return comparison.Match, err
	}
	if before != nil {
		matched, err := matches(before)
		if err != nil {
			return time.Time{}, err
		}
		if matched {
			return time.Time{}, fmt.Errorf("no visible change after input: approved screen already matched before input")
		}
	}
	var last image.Point
	closest := -1.0
	return holdScreen(ctx, frameWatch{changes: e.device.Changes(), capture: e.capture, first: true, expired: func(err error) error {
		if last != old.Rect.Size() {
			return assertion{fmt.Sprintf("wait.screen %s: the capture is %dx%d, the approved image %dx%d: %v%s", u.Screen, last.X, last.Y, old.Rect.Dx(), old.Rect.Dy(), err, e.clues())}
		}
		message := fmt.Sprintf("wait.screen %s: %v", u.Screen, err)
		if closest >= 0 {
			changed, limit := percentPair(closest, percent)
			message += fmt.Sprintf("; the closest capture had %s%% changed, more than %s%%", changed, limit)
		}
		return assertion{message + e.clues()}
	}}, u.Hold(), func(cur *image.RGBA) (bool, error) {
		last = cur.Rect.Size()
		if last != old.Rect.Size() {
			return false, nil
		}
		comparison, err := frame.Compare(old, cur, masks, channel, percent)
		if err != nil {
			return false, assertion{err.Error()}
		}
		if !comparison.Match && (closest < 0 || comparison.Percent < closest) {
			closest = comparison.Percent
		}
		return comparison.Match, nil
	})
}

// holdScreen runs watch until matches has held without interruption for
// hold, and returns when that run of matches began. Every notification is
// judged, so a frame that stops matching restarts the hold.
func holdScreen(ctx context.Context, watch frameWatch, hold time.Duration, matches func(*image.RGBA) (bool, error)) (time.Time, error) {
	timer := time.NewTimer(hold)
	timer.Stop()
	defer timer.Stop()
	var since time.Time
	watch.wake = timer.C
	watch.judge = func(frame *image.RGBA, woke bool) (bool, error) {
		matched, err := matches(frame)
		if err != nil || !matched {
			since = time.Time{}
			timer.Stop()
			return false, err
		}
		if since.IsZero() {
			since = time.Now()
			timer.Reset(hold)
			return hold == 0, nil
		}
		return woke, nil
	}
	err := watchFrames(ctx, watch)
	return since, err
}

// checkpoint is the shot of the scenario named name; validation guarantees
// one for every screen wait.
func (e *execution) checkpoint(name string) spec.Shot {
	for _, step := range spec.ExpandRepeats(e.scenario.Steps) {
		if step.Shot != nil && step.Shot.Name == name {
			return *step.Shot
		}
	}
	return spec.Shot{Name: name}
}

// approvalSettle is the wait that replaces wait.screen while a later shot
// of the scenario is to approve the image it names: the screen must settle,
// with settling's masks plus the shot's, for the wait's stable_for or else
// settling's quiet interval, within the wait's timeout. Matching instead
// would wait for a missing or stale image.
func (e *execution) approvalSettle(u spec.Wait) (spec.Settle, bool) {
	name := u.Screen
	if !e.images.approvesLater(name) {
		return spec.Settle{}, false
	}
	e.images.use(name)
	rule := e.settling
	rule.Masks = append(slices.Clone(rule.Masks), e.checkpoint(name).Masks.Ints()...)
	rule.Quiet = u.StableFor.Or(rule.Quiet)
	rule.Timeout = u.ScreenDeadline()
	return rule, true
}
