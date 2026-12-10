// Package engine executes parsed scenarios through a driver.
package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nao1215/kago/internal/spec"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/flight"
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
	idle      *spec.Probe
	options   Options
	device    driver.Driver
	work      *workdir
	vars      spec.Variables
	baselines string
	screens   string
	artifacts string
	seen      map[string]bool
	// approved names the images this run approved, in update mode.
	approved map[string]bool
	// unread reports input delivered since the application last proved it
	// read its input, whether or not settling followed the input.
	unread bool
	// updated counts the approved images this scenario wrote.
	updated int
	// recording keeps the driver calls, change notifications and frames
	// written next to the report for a failed step.
	recording *flight.Recorder
	// stepStart is when the previous step started; a failed step's
	// recording starts there.
	stepStart time.Time
}

// Run executes one isolated scenario and always closes its driver.
func Run(ctx context.Context, suite *spec.Spec, scenario spec.Scenario, factory driver.Factory, options Options) (result Result) {
	start := time.Now()
	result = Result{Name: scenario.Name, Spec: suite.Path}
	var out outcome
	defer func() {
		out.apply(&result)
		result.Duration = time.Since(start)
	}()
	plan := suite.Resolve(scenario)
	e := execution{suite: suite, scenario: scenario, app: plan.App, settling: plan.Settling, idle: plan.Probe, options: options, seen: map[string]bool{}, approved: map[string]bool{}}
	defer func() { result.SnapshotsUpdated = e.updated }()
	defer func() {
		if e.work != nil {
			out.cleanup(e.work.remove())
		}
	}()
	if err := e.prepare(); err != nil {
		out.fail(err)
		return result
	}
	ctx = driver.WithOperationTimeout(ctx, plan.Timeout)
	device, err := factory(ctx, e.app.Size[0], e.app.Size[1])
	if err != nil {
		out.fail(err)
		return result
	}
	e.recording = flight.New()
	if recordable, ok := device.(driver.Recordable); ok {
		recordable.Record(e.recording.Event)
	}
	e.device = flight.Wrap(device, e.recording)
	defer func() { out.cleanup(device.Close()) }()
	if err := e.launch(ctx); err != nil {
		out.fail(err)
		return result
	}
	defer func() {
		note, err := e.stop(ctx)
		result.Forced = note
		out.fail(err)
	}()
	defer func() {
		rss, err := device.Memory(ctx)
		if err == nil {
			result.RSSEnd = &rss
		}
		out.fail(err)
	}()
	if err := e.steps(ctx, scenario.Steps, &result); err != nil {
		out.fail(err)
		return result
	}
	if err := checkGrowth(scenario, result.Steps); err != nil {
		out.fail(err)
		return result
	}
	out.fail(e.extraBaselines())
	return result
}

// outcome is a scenario's first failure and the cleanup failures after it.
type outcome struct {
	first error
	after []error
}

// fail records err unless an earlier failure explains the scenario.
func (o *outcome) fail(err error) {
	if o.first == nil {
		o.first = err
	}
}

// cleanup records err as the failure, or after an earlier failure as a
// cleanup failure that does not change that failure's class.
func (o *outcome) cleanup(err error) {
	if err == nil {
		return
	}
	if o.first == nil {
		o.first = err
		return
	}
	o.after = append(o.after, err)
}

// apply sets the result's error and class from the first failure and lists
// each cleanup failure on a line of its own after it.
func (o outcome) apply(result *Result) {
	if o.first == nil {
		return
	}
	setFailure(result, o.first)
	for _, err := range o.after {
		result.Error += "\ncleanup: " + err.Error()
	}
}

func (e *execution) steps(ctx context.Context, steps []spec.Step, result *Result) error {
	for _, s := range spec.ExpandRepeats(steps) {
		if err := ctx.Err(); err != nil {
			return err
		}
		trace, err := e.step(ctx, len(result.Steps), s)
		result.Steps = append(result.Steps, trace)
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *execution) step(ctx context.Context, index int, s spec.Step) (trace Trace, err error) {
	start := time.Now()
	from := e.stepStart
	if from.IsZero() {
		from = start
	}
	e.stepStart = start
	trace.Step = s
	e.recording.Note("step", map[string]any{"step": index + 1, "action": s})
	defer func() {
		trace.Duration = time.Since(start)
		if err != nil {
			var fail assertion
			if !errors.As(err, &fail) {
				err = executionError(err)
			}
			trace.Error = err.Error()
		}
		e.recording.Note("step end", map[string]any{"step": index + 1, "reason": trace.Reason, "wait_ms": float64(trace.WaitDuration.Microseconds()) / 1000, "error": trace.Error})
		err = errors.Join(err, e.writeFlight(ctx, index, from, &trace))
	}()
	if err := e.device.SelectWindow(ctx, s.Window); err != nil {
		return trace, err
	}
	if s.Window == driver.Active && s.Shot != nil && !s.Shot.AllowBlank {
		if err := e.awaitPaint(ctx); err != nil {
			return trace, err
		}
	}
	if err := e.traceFrame(ctx, index, "before", &trace); err != nil {
		return trace, err
	}
	err = e.action(ctx, s, &trace)
	if captureErr := e.traceFrame(ctx, index, "after", &trace); captureErr != nil {
		if err != nil {
			return trace, fmt.Errorf("trace capture: %w (step error: %w)", captureErr, err)
		}
		return trace, fmt.Errorf("trace capture: %w", captureErr)
	}
	if err == nil && s.Window == driver.Active {
		// Selection is step-local: later memory samples and traces use the subject again.
		err = e.device.SelectWindow(ctx, "")
	}
	return trace, err
}
func (e *execution) action(ctx context.Context, s spec.Step, t *Trace) error {
	if s.Input().Kind != "" {
		if err := e.idleForInput(ctx); err != nil {
			return err
		}
	}
	if s.Record != nil {
		return e.recordedInput(ctx, s, t)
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
	case s.Burst != nil:
		return e.burst(ctx, s, t)
	case s.Restart != nil:
		t.Reason = "restart"
		start := time.Now()
		err := e.restart(ctx)
		t.WaitDuration = time.Since(start)
		return err
	case s.Exec != nil:
		t.Reason = "exec"
		start := time.Now()
		err := e.exec(ctx, *s.Exec)
		t.WaitDuration = time.Since(start)
		return err
	case s.Wait != nil:
		start := time.Now()
		err := e.wait(ctx, *s.Wait, t)
		t.WaitDuration = time.Since(start)
		return err
	case s.Shot != nil:
		start := time.Now()
		err := e.awaitIdle(ctx, t)
		t.WaitDuration = time.Since(start)
		if err != nil {
			return err
		}
		return e.shot(ctx, *s.Shot, t, s.Window != driver.Active)
	}
	return fmt.Errorf("missing action")
}

// burst waits for app.idle once, sends the burst's inputs without waiting
// between them, and settles once after the last, as an input step does.
func (e *execution) burst(ctx context.Context, s spec.Step, t *Trace) error {
	if err := e.idleForInput(ctx); err != nil {
		return err
	}
	var sent time.Duration
	for _, in := range s.Burst {
		if _, err := e.deliver(ctx, spec.Step(in), t); err != nil {
			return err
		}
		sent += t.InputDuration
	}
	t.InputDuration = sent
	if !e.settling.After(s) {
		return nil
	}
	t.Reason = "stable after input"
	waitStart := time.Now()
	err := e.settleAfterInput(ctx, e.settling.Of(s))
	t.WaitDuration = time.Since(waitStart)
	return err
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
	e.unread = true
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
		code, _ := diag.Of(err)
		result.Output = code == diag.Output
	}
	result.Error = err.Error()
}
