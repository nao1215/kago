package engine

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/frame"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

// admissible rejects a capture that must not be compared or approved: a subject
// checkpoint must have the app.size dimensions, because its baseline lives under
// the app.size directory, and no checkpoint may be blank unless allowed.
func (e *execution) admissible(s spec.Shot, cur *image.RGBA, t *result.Trace, subject bool) error {
	if want := e.deviceSize(); subject && cur.Rect.Size() != want {
		if err := e.artifact(s.Name+"-actual.png", cur, &t.Actual); err != nil {
			return err
		}
		if scale := e.scale.Or(); scale != driver.Unscaled {
			return diag.WindowSize.Errorf("shot %s: the application window is %dx%d device pixels, app.size %dx%d is %dx%d at the display's %d%% scale; the application resized itself", s.Name, cur.Rect.Dx(), cur.Rect.Dy(), e.app.Size[0], e.app.Size[1], want.X, want.Y, scale)
		}
		return diag.WindowSize.Errorf("shot %s: the application window is %dx%d, app.size is %dx%d; the application resized itself; set app.size to [%d, %d] if that size is intended", s.Name, cur.Rect.Dx(), cur.Rect.Dy(), e.app.Size[0], e.app.Size[1], cur.Rect.Dx(), cur.Rect.Dy())
	}
	if !s.AllowBlank && frame.Blank(cur) {
		if err := e.artifact(s.Name+"-actual.png", cur, &t.Actual); err != nil {
			return err
		}
		return diag.BlankCapture.Errorf("shot %s is uniform; inspect %s", s.Name, t.Actual)
	}
	return nil
}

// deviceSize is app.size in the device pixels of the display's scale, the
// size of a subject capture.
func (e *execution) deviceSize() image.Point {
	return image.Pt(e.scale.Length(e.app.Size[0]), e.scale.Length(e.app.Size[1]))
}

// frameStamp tracks both captured frames and changes sampled between captures.
type frameStamp struct {
	frame   uint64
	sampled uint64
}

func (r *stepRecording) frameStamp() frameStamp {
	sampled, _ := r.SampledChanges()
	return frameStamp{frame: r.FrameID(), sampled: sampled}
}

func (r *stepRecording) unchangedAfterInput() bool {
	return r.inputSinceShot && r.lastShot.frame != 0 && r.lastShot == r.frameStamp()
}

// shot checks a checkpoint against its baseline or approves it.
func (e *execution) shot(ctx context.Context, s spec.Shot, t *result.Trace, subject bool) error {
	cur, err := e.device.Capture(driver.WithWitness(ctx))
	if err != nil {
		return err
	}
	captured := e.recording.frameStamp()
	if err := e.admissible(s, cur, t, subject); err != nil {
		return err
	}
	e.seen[s.Name] = true
	if err := savePNG(filepath.Join(e.screens, s.Name+".png"), cur); err != nil {
		return err
	}
	path := filepath.Join(e.baselines, s.Name+".png")
	if e.options.Update {
		if err := savePNG(path, cur); err != nil {
			return err
		}
		e.approved[s.Name] = true
		e.updated++
		if e.options.KeepShots {
			return e.artifact(s.Name+"-actual.png", cur, &t.Actual)
		}
		return nil
	}
	old, loadErr := loadPNG(path)
	if loadErr == nil && !s.AllowBlank && frame.Blank(old) {
		if err := e.artifact(s.Name+"-actual.png", cur, &t.Actual); err != nil {
			return err
		}
		if err := e.artifact(s.Name+"-approved.png", old, &t.Approved); err != nil {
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
	if loadErr == nil && compareErr == nil && comparison.Match {
		if subject {
			e.recording.lastShot = captured
			e.recording.inputSinceShot = false
		}
		if e.options.KeepShots {
			return e.artifact(s.Name+"-actual.png", cur, &t.Actual)
		}
		return nil
	}
	if err := e.artifact(s.Name+"-actual.png", cur, &t.Actual); err != nil {
		return err
	}
	if old != nil {
		if err := e.artifact(s.Name+"-approved.png", old, &t.Approved); err != nil {
			return err
		}
		if err := e.artifact(s.Name+"-diff.png", frame.Difference(old, cur, e.scale.Rectangles(s.Masks.Ints()), channel), &t.Diff); err != nil {
			return err
		}
	}
	if loadErr != nil {
		return assertion{fmt.Sprintf("baseline %s: %v", s.Name, loadErr)}
	}
	if compareErr != nil {
		return assertion{compareErr.Error()}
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
	e.seen[u.Screen] = true
	checkpoint := e.checkpoint(u.Screen)
	old, err := loadPNG(filepath.Join(e.baselines, u.Screen+".png"))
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
	return holdScreen(ctx, frameWatch{changes: e.device.Changes(), capture: e.device.Capture, first: true, expired: func(err error) error {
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
	if !e.approvesLater(name) {
		return spec.Settle{}, false
	}
	e.seen[name] = true
	rule := e.settling
	rule.Masks = append(slices.Clone(rule.Masks), e.checkpoint(name).Masks.Ints()...)
	rule.Quiet = u.StableFor.Or(rule.Quiet)
	rule.Timeout = u.ScreenDeadline()
	return rule, true
}

// approvesLater reports whether, in update mode, a shot of the scenario is
// to approve the named image that this run has not approved yet.
func (e *execution) approvesLater(name string) bool {
	return e.options.Update && !e.approved[name]
}

func (e *execution) artifact(name string, img *image.RGBA, target *string) error {
	path := filepath.Join(e.artifacts, name)
	if err := savePNG(path, img); err != nil {
		return err
	}
	*target = filepath.Join(e.scenario.Name, name)
	return nil
}

func (e *execution) extraBaselines() error {
	paths, err := filesNamed(e.baselines, ".png")
	if err != nil {
		return err
	}
	for _, path := range paths {
		name := strings.TrimSuffix(filepath.Base(path), ".png")
		if e.seen[name] {
			continue
		}
		if !e.options.Update {
			return assertion{"extra baseline: " + path}
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return nil
}
