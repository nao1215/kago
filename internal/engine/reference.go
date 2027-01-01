package engine

import (
	"context"
	"fmt"
	"image"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/frame"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

// reference lives from one particular capture through its final comparison.
type reference struct {
	settings spec.Shot
	image    *image.RGBA
	last     int
}

// lastReferences maps an expanded capture index to its last same_as index.
// A second pass through a repeat can replace a capture before its first use.
func lastReferences(steps []spec.Step) map[int]int {
	latest := map[string]int{}
	last := map[int]int{}
	for i, step := range steps {
		if capture := step.CaptureSettings(); capture != nil {
			latest[capture.Name] = i
		}
		if index, ok := latest[step.SameAs]; ok {
			last[index] = i
		}
	}
	return last
}

// needsPaint extends the active-window paint wait to both kinds of reference.
func (e *execution) needsPaint(step spec.Step) bool {
	if ref := e.frames.references[step.SameAs]; ref != nil {
		return !ref.settings.AllowBlank
	}
	settings := step.CaptureSettings()
	return settings != nil && !settings.AllowBlank
}

// retain keeps the driver's owned pixels only if a later comparison needs them.
func (e *execution) retain(name string, img *image.RGBA) {
	if ref := e.frames.references[name]; ref != nil {
		ref.image = img
	}
}

func (e *execution) remember(ctx context.Context, settings spec.Remember, t *result.Trace) error {
	cur, err := e.checkpointFrame(ctx, spec.Shot(settings), t)
	if err != nil {
		return err
	}
	e.retain(settings.Name, cur)
	return nil
}

func (e *execution) sameAs(ctx context.Context, name string, t *result.Trace) error {
	ref := e.frames.references[name]
	if ref == nil || ref.image == nil {
		return fmt.Errorf("same_as %s has no capture in this execution", name)
	}
	s := ref.settings
	cur, err := e.checkpointFrame(ctx, s, t)
	if err != nil {
		return err
	}
	channel, percent := spec.Thresholds(e.suite.Threshold, s.Threshold)
	comparison, err := frame.Compare(ref.image, cur, e.scale.Rectangles(s.Masks.Ints()), channel, percent)
	if err == nil && comparison.Match {
		return nil
	}
	if ref.image.Rect.Size() != cur.Rect.Size() {
		err = fmt.Errorf("same_as %s: reference size %dx%d differs from captured size %dx%d", name, ref.image.Rect.Dx(), ref.image.Rect.Dy(), cur.Rect.Dx(), cur.Rect.Dy())
	}
	return e.mismatch(s, cur, ref.image, comparison, err, channel, percent, t)
}

// checkpointFrame asks for a witnessed capture for every visual assertion.
func (e *execution) checkpointFrame(ctx context.Context, s spec.Shot, t *result.Trace) (*image.RGBA, error) {
	cur, err := e.capture(driver.WithWitness(ctx))
	if err != nil {
		return nil, err
	}
	return cur, e.admissible(s, cur, t, t.Step.Window != gui.Active)
}

// captureKey names the step in capture diagnostics.
func captureKey(step spec.Step) string {
	switch {
	case step.Remember != nil:
		return "remember"
	case step.SameAs != "":
		return "same_as"
	default:
		return "shot"
	}
}
