package engine

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/spec"
)

// admissible rejects a capture that must not be compared or approved: a subject
// checkpoint must have the app.size dimensions, because its baseline lives under
// the app.size directory, and no checkpoint may be blank unless allowed.
func (e *execution) admissible(s spec.Shot, cur *image.RGBA, t *Trace, subject bool) error {
	if subject && (cur.Rect.Dx() != e.app.Size[0] || cur.Rect.Dy() != e.app.Size[1]) {
		if err := e.artifact(s.Name+"-actual.png", cur, &t.Actual); err != nil {
			return err
		}
		return diag.WindowSize.Errorf("shot %s: the application window is %dx%d, app.size is %dx%d; the application resized itself; set app.size to [%d, %d] if that size is intended", s.Name, cur.Rect.Dx(), cur.Rect.Dy(), e.app.Size[0], e.app.Size[1], cur.Rect.Dx(), cur.Rect.Dy())
	}
	if !s.AllowBlank && BlankFrame(cur) {
		if err := e.artifact(s.Name+"-actual.png", cur, &t.Actual); err != nil {
			return err
		}
		return diag.BlankCapture.Errorf("shot %s is uniform; inspect %s", s.Name, t.Actual)
	}
	return nil
}

// shot checks a checkpoint against its baseline or approves it.
func (e *execution) shot(ctx context.Context, s spec.Shot, t *Trace, subject bool) error {
	cur, err := e.device.Capture(ctx)
	if err != nil {
		return err
	}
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
	if loadErr == nil && !s.AllowBlank && BlankFrame(old) {
		if err := e.artifact(s.Name+"-actual.png", cur, &t.Actual); err != nil {
			return err
		}
		if err := e.artifact(s.Name+"-approved.png", old, &t.Approved); err != nil {
			return err
		}
		return diag.BlankCapture.Errorf("approved shot %s is uniform or entirely transparent; review and replace the baseline", s.Name)
	}
	channel, percent := spec.Thresholds(e.suite.Threshold, s.Threshold)
	var comparison Comparison
	var compareErr error
	if loadErr == nil {
		comparison, compareErr = Compare(old, cur, s.Masks, channel, percent)
	}
	if loadErr == nil && compareErr == nil && comparison.Match {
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
		if err := e.artifact(s.Name+"-diff.png", difference(old, cur, s.Masks, channel), &t.Diff); err != nil {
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

// awaitScreen waits until the capture matches the approved image wait.screen
// names. With before, the image must not match before the input. A capture
// of another size than the approved image has not matched yet, as a window
// that is still resizing; an unreadable baseline or an invalid comparison
// fails at once.
func (e *execution) awaitScreen(ctx context.Context, u spec.Wait, before *image.RGBA) error {
	e.seen[u.Screen] = true
	old, err := loadPNG(filepath.Join(e.baselines, u.Screen+".png"))
	if err != nil {
		return assertion{err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, u.ScreenDeadline())
	defer cancel()
	channel, percent := spec.Thresholds(e.suite.Threshold, spec.Threshold{})
	if err := spec.CheckComparison(channel, percent, u.Masks); err != nil {
		return err
	}
	matches := func(cur *image.RGBA) (bool, error) {
		if cur.Rect.Size() != old.Rect.Size() {
			return false, nil
		}
		comparison, err := Compare(old, cur, u.Masks, channel, percent)
		return comparison.Match, err
	}
	if before != nil {
		matched, err := matches(before)
		if err != nil {
			return err
		}
		if matched {
			return fmt.Errorf("no visible change after input: approved screen already matched before input")
		}
	}
	var last image.Point
	return watchFrames(ctx, frameWatch{changes: e.device.Changes(), capture: e.device.Capture, first: true, expired: func(err error) error {
		if last != old.Rect.Size() {
			return assertion{fmt.Sprintf("wait.screen %s: the capture is %dx%d, the approved image %dx%d: %v", u.Screen, last.X, last.Y, old.Rect.Dx(), old.Rect.Dy(), err)}
		}
		return assertion{fmt.Sprintf("wait.screen %s: %v", u.Screen, err)}
	}, judge: func(cur *image.RGBA, _ bool) (bool, error) {
		last = cur.Rect.Size()
		matched, err := matches(cur)
		if err != nil {
			return false, assertion{err.Error()}
		}
		return matched, nil
	}})
}

// approvalSettle is the wait that replaces wait.screen while a later shot
// of the scenario is to approve the image it names: the screen must settle,
// with settling's quiet interval and masks plus the wait's masks, within the
// wait's timeout. Matching instead would wait for a missing or stale image.
func (e *execution) approvalSettle(u spec.Wait) (spec.Settle, bool) {
	name := u.Screen
	if !e.approvesLater(name) {
		return spec.Settle{}, false
	}
	e.seen[name] = true
	rule := e.settling
	rule.Masks = append(slices.Clone(rule.Masks), u.Masks...)
	rule.Timeout = u.ScreenDeadline()
	return rule, true
}

// approvesLater reports whether, in update mode, a shot of the scenario is
// to approve the named image that this run has not approved yet.
func (e *execution) approvesLater(name string) bool {
	if !e.options.Update || e.approved[name] {
		return false
	}
	return slices.ContainsFunc(spec.ExpandRepeats(e.scenario.Steps), func(step spec.Step) bool {
		return step.Shot != nil && step.Shot.Name == name
	})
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
	paths, err := filepath.Glob(filepath.Join(e.baselines, "*.png"))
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
