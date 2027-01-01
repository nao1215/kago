// Package engine executes parsed scenarios through a driver.
package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nao1215/kago/internal/artifact"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/result"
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
	// Artifacts is the trace output directory. Each admissible shot is
	// also written to Artifacts/__screens__ in the layout of approved images,
	// so the directory can be copied over them.
	Artifacts string
}

type assertion struct{ message string }

// Error returns the assertion failure detail.
func (a assertion) Error() string { return a.message }

type execution struct {
	samples  map[string]int
	suite    *spec.Spec
	scenario spec.Scenario
	app      spec.App
	settling spec.Settle
	idle     *spec.Probe
	options  Options
	device   driver.Driver
	// poster is the device when it reports when it began posting input.
	poster driver.Poster
	work   *workdir
	vars   spec.Variables
	// images are the scenario's approved images and their use in this run.
	images approvedImages
	// unread reports input delivered since the application last proved it
	// read its input, whether or not settling followed the input.
	unread bool
	// evidence is what the scenario leaves for its failed or debugged steps.
	evidence evidence
	// frames tracks the captures of this scenario attempt.
	frames frames
	// scale is the display scale the driver captures at, driver.Unscaled
	// for a driver that is not driver.Scaled. Other scales keep approved
	// images of their own, and masks and the subject's size convert to it.
	scale driver.Scale
}

// Run executes one isolated scenario and always closes its driver.
func Run(ctx context.Context, suite *spec.Spec, scenario spec.Scenario, factory driver.Factory, options Options) (res result.Result) {
	start := time.Now()
	res = result.Result{Name: scenario.Name, Spec: suite.Path}
	var out outcome
	defer func() {
		out.apply(&res)
		res.Duration = time.Since(start)
	}()
	plan := suite.Resolve(scenario)
	e := execution{suite: suite, scenario: scenario, app: plan.App, settling: plan.Settling, idle: plan.Probe, options: options}
	defer func() { res.SnapshotsUpdated = e.images.updated }()
	defer func() {
		if e.work != nil {
			out.cleanup(e.work.remove())
		}
	}()
	if err := e.prepare(); err != nil {
		out.fail(err)
		return res
	}
	ctx = driver.WithOperationTimeout(ctx, plan.Timeout)
	device, err := factory(ctx, e.app.Size[0], e.app.Size[1])
	if err != nil {
		out.fail(err)
		return res
	}
	if scaled, ok := device.(driver.Scaled); ok {
		e.scale = scaled.Scale()
	}
	// The images of a scale other than 100% have a directory of their own.
	baselines, screens, artifacts := artifact.Layout(e.suite.Path, e.options.Artifacts, e.options.Platform, e.app.Size, e.scale.Suffix(), e.scenario.Name)
	e.images = newApprovedImages(baselines, screens, e.options.Update)
	e.evidence.dir, e.evidence.scenario = artifacts, e.scenario.Name
	e.attach(device)
	defer func() { out.cleanup(device.Close()) }()
	if err := e.launch(ctx); err != nil {
		out.fail(err)
		return res
	}
	// Registered before the stop, so it runs after it: the log holds
	// everything the application wrote, its last words on quitting included.
	defer func() { out.cleanup(e.writeApplicationLog()) }()
	defer func() {
		note, err := e.stop(ctx)
		res.Forced = note
		out.fail(err)
	}()
	defer func() {
		rss, err := device.Memory(ctx)
		if err == nil {
			res.RSSEnd = &rss
		}
		// An application that exited, as a quit shortcut in the last step
		// makes it, has no end RSS; Stop still fails an unclean exit.
		if !errors.Is(err, driver.ErrExited) {
			out.fail(err)
		}
	}()
	if err := e.steps(ctx, scenario.Steps, &res); err != nil {
		out.fail(err)
		return res
	}
	if err := checkGrowth(scenario, res.Steps); err != nil {
		out.fail(err)
		return res
	}
	out.fail(e.images.extra())
	return res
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
func (o outcome) apply(res *result.Result) {
	if o.first == nil {
		return
	}
	setFailure(res, o.first)
	for _, err := range o.after {
		res.Error += "\ncleanup: " + err.Error()
	}
}

func (e *execution) steps(ctx context.Context, steps []spec.Step, res *result.Result) error {
	steps = spec.ExpandRepeats(steps)
	last := lastReferences(steps)
	e.frames.references = make(map[string]*reference)
	for i, s := range steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if end, needed := last[i]; needed {
			settings := s.CaptureSettings()
			e.frames.references[settings.Name] = &reference{settings: *settings, last: end}
		}
		trace, err := e.step(ctx, len(res.Steps), s)
		if ref := e.frames.references[s.SameAs]; ref != nil && ref.last == i {
			delete(e.frames.references, s.SameAs)
		}
		res.Steps = append(res.Steps, trace)
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *execution) step(ctx context.Context, index int, s spec.Step) (trace result.Trace, err error) {
	start := time.Now()
	from := e.evidence.stepStart
	if from.IsZero() {
		from = start
	}
	e.evidence.stepStart = start
	trace.Step = s
	e.evidence.Note("step", map[string]any{"step": index + 1, "action": s})
	output, _ := e.device.Output()
	e.evidence.marks = append(e.evidence.marks, outputMark{step: index + 1, millis: e.evidence.Elapsed(), offset: len(output)})
	defer func() {
		trace.Duration = time.Since(start)
		if err != nil {
			var fail assertion
			if !errors.As(err, &fail) {
				err = executionError(err)
			}
			trace.Error = err.Error()
		}
		e.evidence.Note("step end", map[string]any{"step": index + 1, "reason": trace.Reason, "wait_ms": float64(trace.WaitDuration.Microseconds()) / 1000, "error": trace.Error})
		err = errors.Join(err, e.writeFlight(ctx, index, from, &trace))
	}()
	if s.Window == gui.Active {
		e.frames.shot = frameStamp{}
	}
	if err := e.device.SelectWindow(ctx, s.Window); err != nil {
		return trace, err
	}
	if s.Window == gui.Active && e.needsPaint(s) {
		if err := e.awaitPaint(ctx); err != nil {
			return trace, err
		}
	}
	if err := e.traceFrame(ctx, index, "before", &trace); err != nil {
		return trace, err
	}
	err = e.action(ctx, s, &trace)
	// A step that makes the application quit, such as a quit shortcut, leaves
	// no window for the frame after it; that is the step's outcome, not a
	// failure. Stop still fails an unclean exit, and a later step that needs
	// a window fails on its own.
	if captureErr := e.traceFrame(ctx, index, "after", &trace); captureErr != nil && !errors.Is(captureErr, driver.ErrExited) {
		if err != nil {
			return trace, fmt.Errorf("trace capture: %w (step error: %w)", captureErr, err)
		}
		return trace, fmt.Errorf("trace capture: %w", captureErr)
	}
	if s.Shot != nil && trace.ChangedPercent != nil && e.frames.unchangedAfterInput() {
		err = diag.StaleFrame.Errorf("%w (no visible change after input)", err)
	}
	if err == nil && s.Window == gui.Active {
		// Selection is step-local: later memory samples and traces use the subject again.
		err = e.device.SelectWindow(ctx, "")
	}
	return trace, err
}
func (e *execution) action(ctx context.Context, s spec.Step, t *result.Trace) error {
	reaction := e.frames.reaction
	e.frames.reaction = nil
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
		return e.settleInput(ctx, s, t)
	}
	switch {
	case s.Burst != nil:
		return e.burst(ctx, s, t)
	case s.Resize != nil:
		t.Reason = "resize"
		return timed(t, func() error { return e.resize(ctx, [2]int(s.Resize)) })
	case s.Restart != nil:
		t.Reason = "restart"
		return timed(t, func() error { return e.restart(ctx) })
	case s.Exec != nil:
		t.Reason = "exec"
		return timed(t, func() error { return e.exec(ctx, *s.Exec) })
	case s.Clipboard != nil:
		t.Reason = "clipboard"
		return timed(t, func() error { return e.copy(ctx, *s.Clipboard) })
	case s.Wait != nil:
		return timed(t, func() error { return e.wait(ctx, *s.Wait, t) })
	case s.Shot != nil || s.Remember != nil || s.SameAs != "":
		if err := timed(t, func() error { return e.awaitIdle(ctx, t) }); err != nil {
			return err
		}
		if s.Remember != nil {
			return e.remember(ctx, *s.Remember, t)
		}
		if s.SameAs != "" {
			return e.sameAs(ctx, s.SameAs, t)
		}
		return e.shot(ctx, *s.Shot, t, s.Window != gui.Active, reaction)
	}
	return fmt.Errorf("missing action")
}

// timed runs wait and records its duration as the step's wait.
func timed(t *result.Trace, wait func() error) error {
	start := time.Now()
	err := wait()
	t.WaitDuration = time.Since(start)
	return err
}

// settleInput settles after the step's input unless the step or the
// scenario turned that off.
func (e *execution) settleInput(ctx context.Context, s spec.Step, t *result.Trace) error {
	if !e.settling.After(s) {
		return nil
	}
	t.Reason = "stable after input"
	rule := e.settling.Of(s)
	deadline := time.Now().Add(rule.Timeout)
	if err := timed(t, func() error { return e.settleAfterInput(ctx, rule) }); err != nil {
		return err
	}
	if s.Window != gui.Active {
		e.frames.reaction = &pendingReaction{masks: rule.Masks, quiet: rule.Quiet, deadline: deadline}
	}
	return nil
}

// burst waits for app.idle once, sends the burst's inputs without waiting
// between them, and settles once after the last, as an input step does.
func (e *execution) burst(ctx context.Context, s spec.Step, t *result.Trace) error {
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
	return e.settleInput(ctx, s, t)
}

// deliver sends the step's input and returns when delivery started: when
// the driver began posting it, after it found and raised the window, if
// the driver reports that.
func (e *execution) deliver(ctx context.Context, s spec.Step, t *result.Trace) (time.Time, error) {
	in := s.Input()
	if in.Kind == gui.Type {
		if err := e.vars.Guard("type", in.Text, false); err != nil {
			return time.Now(), err
		}
		in.Text = e.expandField("type", in.Text)
	}
	start := time.Now()
	e.unread = true
	err := e.device.Input(ctx, in)
	if err == nil {
		e.frames.inputSinceShot = true
	}
	t.InputDuration = time.Since(start)
	if posted, ok := e.posted(); ok && posted.After(start) {
		start = posted
	}
	return start, err
}

// executionError classifies an error that is not an assertion failure. A
// driver's SizeError becomes the window-size diagnostic with the app.size that fits.
func executionError(err error) error {
	var size *gui.SizeError
	if _, coded := diag.Of(err); coded || !errors.As(err, &size) {
		return diag.Ensure(err, diag.Execution)
	}
	fit := size.Fits()
	if size.Hint == "" {
		return diag.WindowSize.Errorf("%w; raise app.size to at least [%d, %d] or check application sizing constraints", err, fit[0], fit[1])
	}
	return diag.WindowSize.Errorf("%w; raise app.size to at least [%d, %d]", err, fit[0], fit[1])
}

func setFailure(res *result.Result, err error) {
	var fail assertion
	res.Execution = !errors.As(err, &fail)
	if res.Execution {
		err = executionError(err)
	}
	if code, ok := diag.Of(err); ok {
		res.Code = code.String()
		res.Output = res.Execution && code == diag.Output
	}
	res.Error = err.Error()
}
