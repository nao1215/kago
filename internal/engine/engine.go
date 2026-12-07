// Package engine executes parsed scenarios through a driver.
package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/nao1215/kago/internal/spec"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
)

// Options controls baseline approval and artifact retention.
type Options struct {
	// Platform selects the baseline namespace supplied by CLI wiring.
	Platform string

	// Update approves captured checkpoints and removes obsolete baselines.
	Update bool
	// DebugSteps retains full frames and driver state around every step.
	DebugSteps bool
	// KeepShots retains passing full-resolution captures.
	KeepShots bool
	// Artifacts is the trace output directory. Every admissible capture is
	// also written to Artifacts/__screens__ in the layout of approved images,
	// so the directory can be copied over them.
	Artifacts string
}

type assertion struct{ message string }

// Error returns the assertion failure detail.
func (a assertion) Error() string { return a.message }

type execution struct {
	samples   map[string]int
	suite     *spec.Spec
	scenario  spec.Scenario
	app       spec.App
	settling  spec.Settle
	ready     *spec.Probe
	options   Options
	device    driver.Driver
	work      string
	vars      spec.Variables
	baselines string
	screens   string
	artifacts string
	seen      map[string]bool
}

// Run executes one isolated scenario and always closes its driver.
func Run(ctx context.Context, suite *spec.Spec, scenario spec.Scenario, factory driver.Factory, options Options) (result Result) {
	start := time.Now()
	result = Result{Name: scenario.Name, Spec: suite.Path}
	defer func() { result.Duration = time.Since(start) }()
	plan := suite.Resolve(scenario)
	e := execution{suite: suite, scenario: scenario, app: plan.App, settling: plan.Settling, ready: plan.Probe, options: options, seen: map[string]bool{}}
	defer func() {
		if e.work != "" {
			if err := os.RemoveAll(e.work); err != nil {
				setFailure(&result, fmt.Errorf("%s; cleanup: %w", result.Error, err))
			}
		}
	}()
	if err := e.prepare(); err != nil {
		setFailure(&result, err)
		return result
	}
	ctx = driver.WithOperationTimeout(ctx, plan.Timeout)
	device, err := factory(ctx, e.app.Size[0], e.app.Size[1])
	if err != nil {
		setFailure(&result, err)
		return result
	}
	e.device = device
	defer func() {
		if err := device.Close(); err != nil {
			setFailure(&result, errors.Join(errors.New(result.Error), err))
		}
	}()
	if err := e.launch(ctx); err != nil {
		setFailure(&result, err)
		return result
	}
	defer func() {
		note, err := e.stop(ctx)
		result.Forced = note
		if err != nil && result.Error == "" {
			setFailure(&result, err)
		}
	}()
	defer func() {
		rss, err := device.Memory(ctx)
		if err != nil {
			if result.Error == "" {
				setFailure(&result, err)
			}
		} else {
			result.RSSEnd = &rss
		}
	}()
	if err := e.steps(ctx, scenario.Steps, &result); err != nil {
		setFailure(&result, err)
		return result
	}
	if err := checkGrowth(scenario, result.Steps); err != nil {
		setFailure(&result, err)
		return result
	}

	if err := e.extraBaselines(); err != nil {
		setFailure(&result, err)
	}
	return result
}

func (e *execution) steps(ctx context.Context, steps []spec.Step, result *Result) error {
	steps = spec.ExpandRepeats(steps)
	for i := 0; i < len(steps); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var completion *Trace
		if steps[i].Measure != "" && spec.FollowingWait(steps, i) != nil {
			completion = &Trace{Step: steps[i+1]}
		}
		trace, err := e.step(ctx, len(result.Steps), steps[i], completion)
		if completion != nil && completion.Reason != "" {
			trace.Duration -= completion.Duration
			trace.WaitDuration = 0
			completion.Before, completion.After = trace.Before, trace.After
			result.Steps = append(result.Steps, trace, *completion)
			i++
		} else {
			result.Steps = append(result.Steps, trace)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *execution) step(ctx context.Context, index int, s spec.Step, completion *Trace) (trace Trace, err error) {
	start := time.Now()
	trace.Step = s
	defer func() {
		trace.Duration = time.Since(start)
		if err != nil {
			var fail assertion
			if !errors.As(err, &fail) {
				err = executionError(err)
			}
			trace.Error = err.Error()
			if completion != nil && completion.Reason != "" {
				completion.Error = trace.Error
			}
		}
	}()
	if selector, ok := e.device.(driver.WindowSelector); ok {
		if err := selector.SelectWindow(ctx, s.Window); err != nil {
			return trace, err
		}
	} else if s.Window == driver.Active {
		return trace, fmt.Errorf("driver does not support window: %s", driver.Active)
	}
	if s.Window == driver.Active && s.Shot != nil && !s.Shot.AllowBlank {
		if err := e.awaitPaint(ctx); err != nil {
			return trace, err
		}
	}
	if err := e.traceFrame(ctx, index, "before", &trace); err != nil {
		return trace, err
	}
	err = e.action(ctx, s, &trace, completion)
	if captureErr := e.traceFrame(ctx, index, "after", &trace); captureErr != nil {
		return trace, fmt.Errorf("trace capture: %w (step error: %v)", captureErr, err)
	}
	if selector, ok := e.device.(driver.WindowSelector); ok && err == nil && s.Window == driver.Active {
		// Selection is step-local: later memory samples and traces use the subject again.
		err = selector.SelectWindow(ctx, "")
	}
	return trace, err
}
func (e *execution) action(ctx context.Context, s spec.Step, t *Trace, completion *Trace) error {
	if s.Input().Kind != "" {
		if err := e.readyForInput(ctx); err != nil {
			return err
		}
	}
	if s.Measure != "" {
		return e.measuredInput(ctx, s, t, completion)
	}
	if s.Input().Kind != "" {
		if _, err := e.deliver(ctx, s, t); err != nil {
			return err
		}
		if e.settling.After(s) {
			t.Reason = "stable after input"
			waitStart := time.Now()
			err := e.settleAfterInput(ctx, e.settling.Of(s))
			t.WaitDuration = time.Since(waitStart)
			return err
		}
		return nil
	}
	switch {
	case s.Wait != nil:
		start := time.Now()
		err := e.wait(ctx, *s.Wait, t)
		t.WaitDuration = time.Since(start)
		return err
	case s.Shot != nil:
		start := time.Now()
		err := e.awaitReady(ctx, t)
		t.WaitDuration = time.Since(start)
		if err != nil {
			return err
		}
		return e.shot(ctx, *s.Shot, t, s.Window != driver.Active)
	}
	return fmt.Errorf("missing action")
}

// deliver sends the step's input and returns when delivery started.
func (e *execution) deliver(ctx context.Context, s spec.Step, t *Trace) (time.Time, error) {
	in := s.Input()
	if in.Kind == driver.Type {
		if err := e.vars.Guard("type", in.Text, false); err != nil {
			return time.Now(), err
		}
		in.Text = e.expandField("type", in.Text)
	}
	start := time.Now()
	err := e.device.Input(ctx, in)
	t.InputDuration = time.Since(start)
	return start, err
}

// executionError classifies an error that is not an assertion failure. A
// driver's SizeError becomes the window-size diagnostic with the app.size that fits.
func executionError(err error) error {
	var size *driver.SizeError
	if _, coded := diag.Of(err); coded || !errors.As(err, &size) {
		return diag.Ensure(err, diag.Execution)
	}
	fit := size.Fits()
	if size.Hint == "" {
		return diag.WindowSize.Errorf("%w; raise app.size to at least [%d, %d] or check application sizing constraints", err, fit[0], fit[1])
	}
	return diag.WindowSize.Errorf("%w; raise app.size to at least [%d, %d]", err, fit[0], fit[1])
}

func setFailure(result *Result, err error) {
	var fail assertion
	result.Execution = !errors.As(err, &fail)
	if result.Execution {
		err = executionError(err)
	}
	result.Error = err.Error()
}
