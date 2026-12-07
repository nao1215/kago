// Package engine executes parsed scenarios through a driver.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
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

// Result records one scenario's execution and classification.
type Result struct {
	// RSSEnd records process-tree resident bytes before cleanup.
	RSSEnd *uint64 `json:"rss_end_bytes,omitempty"`
	// Name identifies the scenario.
	Name string `json:"name"`
	// Spec identifies its source.
	Spec string `json:"spec"`
	// Steps contains the ordered trace.
	Steps []Trace `json:"steps"`
	// Error is empty on success.
	Error string `json:"error,omitempty"`
	// Execution distinguishes infrastructure errors from assertion failures.
	Execution bool `json:"execution_error,omitempty"`
	// Duration measures the complete scenario in nanoseconds.
	Duration time.Duration `json:"duration_ns"`
	// Forced says how kago had to signal an application that did not exit when asked.
	Forced string `json:"forced_stop,omitempty"`
}

// Trace captures input, waiting and visual evidence for one step.
type Trace struct {
	// Measurement records a successful measured input before trace rendering.
	Measurement *Measurement `json:"measurement,omitempty"`
	// InputDuration measures driver input delivery separately from waiting.
	InputDuration time.Duration `json:"input_duration_ns,omitempty"`
	// WaitDuration measures the wait after an input operation.
	WaitDuration time.Duration `json:"wait_duration_ns,omitempty"`
	// CaptureDuration measures frame capture and trace image generation.
	CaptureDuration time.Duration `json:"capture_duration_ns,omitempty"`
	// DebugBefore locates the full frame preceding the action.
	DebugBefore string `json:"debug_before,omitempty"`
	// DebugAfter locates the full frame following the action.
	DebugAfter string `json:"debug_after,omitempty"`
	// BeforeState records optional driver state preceding the action.
	BeforeState map[string]any `json:"before_state,omitempty"`
	// AfterState records optional driver state following the action.
	AfterState map[string]any `json:"after_state,omitempty"`
	// Step is the authored action.
	Step spec.Step `json:"step"`
	// Reason identifies the wait contract.
	Reason string `json:"wait_reason,omitempty"`
	// Duration measures execution in nanoseconds.
	Duration time.Duration `json:"duration_ns"`
	// Before locates the preceding thumbnail.
	Before string `json:"before,omitempty"`
	// After locates the resulting thumbnail.
	After string `json:"after,omitempty"`
	// Actual locates a retained captured PNG.
	Actual string `json:"actual,omitempty"`
	// Approved locates a copy of the approved PNG on failure.
	Approved string `json:"approved,omitempty"`
	// Diff locates a magenta difference PNG.
	Diff string `json:"diff,omitempty"`
	// Error describes a failed step.
	Error string `json:"error,omitempty"`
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

func (e *execution) prepare() error {
	work, err := os.MkdirTemp("", "kago-scenario-")
	if err != nil {
		return err
	}
	e.work = work
	e.vars = spec.NewVariables(work, e.suite.Path, e.scenario.Name)
	screens := filepath.Join("__screens__", fmt.Sprintf("%s-%dx%d", e.options.Platform, e.app.Size[0], e.app.Size[1]), e.scenario.Name)
	e.baselines = filepath.Join(filepath.Dir(e.suite.Path), screens)
	e.screens = filepath.Join(e.options.Artifacts, screens)
	e.artifacts = filepath.Join(e.options.Artifacts, e.scenario.Name)
	for _, f := range e.app.Fixtures {
		if err := e.fixture(f); err != nil {
			return err
		}
	}
	return nil
}

// fixture writes one fixture into the workdir as atago's fixture step does:
// the path is confined to the workdir and from is read beside the spec.
func (e *execution) fixture(f spec.Fixture) error {
	path, err := e.resolvePath("fixtures[].path", "workdir_file", e.expandField("path", f.Path))
	if err != nil {
		return err
	}
	data := []byte(e.expandField("content", f.Content))
	if f.From != "" {
		from, err := e.resolvePath("fixtures[].from", "spec_file", e.expandField("from", f.From))
		if err != nil {
			return err
		}
		// #nosec G304 -- The spec names the fixture source to copy.
		data, err = os.ReadFile(from)
		if err != nil {
			return fmt.Errorf("fixture %q: copy from %q: %w", f.Path, f.From, err)
		}
	}
	if err := writeBytes(path, data); err != nil {
		return fmt.Errorf("fixture %q: %w", f.Path, err)
	}
	return nil
}

func (e *execution) launch(ctx context.Context) error {
	env := map[string]string{}
	for k, v := range e.app.Env {
		env[k] = e.expandField("env", v)
	}
	if err := e.vars.Guard("app.command", e.app.Command, e.app.RunsInShell()); err != nil {
		return err
	}
	if err := e.vars.Guard("app.cwd", e.app.Cwd, false); err != nil {
		return err
	}
	command, args, err := spec.CommandLine(e.expandField("command", e.app.Command), e.app.RunsInShell())
	if err != nil {
		return err
	}
	dir, err := e.resolvePath("app.cwd", "dir", e.expandField("cwd", e.app.Cwd))
	if err != nil {
		return err
	}
	app := driver.App{WindowTitle: e.app.WindowTitle, Command: command, Args: args, Env: env, Dir: dir}
	if err := e.device.Launch(ctx, app); err != nil {
		return err
	}
	if e.ready != nil {
		ready, err := e.resolveProbe(*e.ready)
		if err != nil {
			return err
		}
		if _, err := waitFile(ctx, ready); err != nil {
			return err
		}
	}
	// A first checkpoint that declares a blank start screen accepts a blank frame as settled.
	if first := firstShot(e.scenario.Steps); first == nil || !first.AllowBlank {
		if err := e.awaitPaint(ctx); err != nil {
			return err
		}
	}
	return e.stable(ctx, e.settling)
}

// stop ends the application before the driver closes. With app.quit it
// creates the quit file and waits for the exit; a timeout fails the scenario.
// Without it the driver asks the application to close its windows and names
// its request and grace in the exit. Either
// way an application that does not exit is signaled, and the note says so.
func (e *execution) stop(ctx context.Context) (string, error) {
	stopper, ok := e.device.(driver.Stopper)
	if !ok {
		return "", nil
	}
	var grace time.Duration
	var request string
	quit := e.app.Quit
	if quit != nil {
		path, err := e.resolvePath("app.quit.file", "workdir_file", e.expandField("file", quit.File))
		if err != nil {
			return "", err
		}
		if err := writeBytes(path, nil); err != nil {
			return "", err
		}
		grace, request = quit.Deadline(), "kago created "+path
	}
	exit, err := stopper.Stop(ctx, grace)
	if err != nil || exit.Signal == "" {
		return "", err
	}
	if quit == nil {
		grace, request = exit.Grace, exit.Request
	}
	note := fmt.Sprintf("the application did not exit within %s after %s; kago sent %s", grace, request, exit.Signal)
	if exit.Unrequested {
		note = fmt.Sprintf("no application window accepts %s; kago sent %s", request, exit.Signal)
	}
	if quit != nil {
		return note, fmt.Errorf("quit: %s", note)
	}
	return note, nil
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
	for {
		frame, err := e.device.Capture(wait)
		if err != nil {
			if ctx.Err() == nil && wait.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
				return nil
			}
			return err
		}
		if !BlankFrame(frame) {
			return nil
		}
		select {
		case <-wait.Done():
			return ctx.Err()
		case _, ok := <-e.device.Changes():
			if !ok {
				return fmt.Errorf("driver notification stream closed")
			}
		}
	}
}

// firstShot returns the first checkpoint the steps reach, looking inside repeats.
func firstShot(steps []spec.Step) *spec.Shot {
	for _, step := range spec.ExpandRepeats(steps) {
		if step.Shot != nil {
			return step.Shot
		}
	}
	return nil
}
func (e *execution) stable(ctx context.Context, s spec.Settle) error {
	var last *image.RGBA
	err := WaitStable(ctx, e.device.Changes(), func(ctx context.Context) (*image.RGBA, error) {
		frame, err := e.device.Capture(ctx)
		if err == nil {
			last = frame
		}
		return frame, err
	}, s.Masks, s.Quiet, s.Timeout)
	if err != nil && last != nil {
		var path string
		if writeErr := e.artifact("unstable-actual.png", last, &path); writeErr != nil {
			return errors.Join(err, writeErr)
		}
		return fmt.Errorf("%w; last frame: %s", err, path)
	}
	return err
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
func (e *execution) traceFrame(ctx context.Context, index int, phase string, t *Trace) error {
	start := time.Now()
	defer func() { t.CaptureDuration += time.Since(start) }()
	frame, err := e.device.Capture(ctx)
	if err != nil {
		return err
	}
	name, err := e.thumbnail(index, phase, frame)
	if err != nil {
		return err
	}
	if phase == "before" {
		t.Before = name
	} else {
		t.After = name
	}
	if !e.options.DebugSteps {
		return nil
	}
	var debug string
	if err := e.artifact(fmt.Sprintf("%03d-%s.png", index+1, phase), frame, &debug); err != nil {
		return err
	}
	var state map[string]any
	if inspector, ok := e.device.(driver.Inspector); ok {
		state, err = inspector.Inspect(ctx)
		if err != nil {
			return err
		}
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := writeBytes(filepath.Join(e.artifacts, fmt.Sprintf("%03d-%s-state.json", index+1, phase)), data); err != nil {
		return err
	}
	if phase == "before" {
		t.DebugBefore = debug
		t.BeforeState = state
	} else {
		t.DebugAfter = debug
		t.AfterState = state
	}
	return nil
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

// awaitReady holds a shot until app.ready holds again, so an application that
// reports readiness is never captured while it reports being busy. The file
// must hold for its stable_for, and when it did not hold or was written while
// kago watched, the screen settles and the file is checked again, so the
// capture follows the repaint that ended the busy period. Earlier input is
// already read and settled, so a value left from before the input is the
// application's current state. The whole wait is bounded by app.ready's timeout.
func (e *execution) awaitReady(ctx context.Context, t *Trace) error {
	if e.ready == nil {
		return nil
	}
	p, err := e.resolveProbe(*e.ready)
	if err != nil {
		return err
	}
	t.Reason = "app.ready"
	ctx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	for {
		w, err := newFileWait(p, false)
		if err != nil {
			return err
		}
		_, err = w.wait(ctx)
		changed := w.state.changed
		w.close()
		if err != nil {
			return fmt.Errorf("shot: %w", err)
		}
		if !changed {
			return nil
		}
		if err := e.stable(ctx, e.settling); err != nil {
			return err
		}
	}
}

// readyForInput holds an input until app.ready holds, because an application
// that reports being busy may drop the input or apply it to the state it is
// leaving. A file that holds and was last written at least stable_for ago has
// held that long, so the input goes at once and keys pressed in a row cost a
// file read each. Shots do not take this shortcut: their approved images were
// taken after the full hold, and tooltips that appear a moment after the
// pointer rests depend on that timing. The wait is bounded by app.ready's timeout.
func (e *execution) readyForInput(ctx context.Context) error {
	if e.ready == nil {
		return nil
	}
	p, err := e.resolveProbe(*e.ready)
	if err != nil {
		return err
	}
	if ok, err := alreadyHeld(p); err != nil || ok {
		return err
	}
	if _, err := waitFile(ctx, p); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	return nil
}

// activationRounds bounds how often settling after input starts again because
// the window manager activated another client meanwhile.
const activationRounds = 3

// settleAfterInput waits until the application has read the delivered input,
// then for the settling quiet interval, so the interval starts after the
// application could react: a busy application read a click later than the
// quiet interval on CI and the shot showed the frame from before it. When the
// active client changed meanwhile, such as a dialog opening or closing, it
// fences and settles again, because toolkits repaint the active and inactive
// state only after reading the focus change.
func (e *execution) settleAfterInput(ctx context.Context, rule spec.Settle) error {
	fence, ok := e.device.(driver.InputFence)
	if !ok {
		return e.stable(ctx, rule)
	}
	for round := 1; ; round++ {
		active := fence.ActiveClient()
		read, cancel := context.WithTimeout(ctx, rule.Timeout)
		err := fence.AwaitInputRead(read)
		cancel()
		if err != nil {
			return err
		}
		if err := e.stable(ctx, rule); err != nil {
			return err
		}
		if round == activationRounds || fence.ActiveClient() == active {
			return nil
		}
	}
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

// awaitScreen waits until the capture matches the approved image wait.screen
// names. With before, the image must not match before the input.
func (e *execution) awaitScreen(ctx context.Context, u spec.Wait, before *image.RGBA) error {
	e.seen[u.Screen] = true
	old, err := loadPNG(filepath.Join(e.baselines, u.Screen+".png"))
	if err != nil {
		return assertion{err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, u.ScreenDeadline())
	defer cancel()
	channel, percent := spec.Thresholds(e.suite.Threshold, spec.Threshold{})
	if before != nil {
		comparison, err := Compare(old, before, u.Masks, channel, percent)
		if err != nil {
			return err
		}
		if comparison.Match {
			return fmt.Errorf("no visible change after input: approved screen already matched before input")
		}
	}
	for {
		cur, err := e.device.Capture(ctx)
		if err != nil {
			return err
		}
		comparison, err := Compare(old, cur, u.Masks, channel, percent)
		if err != nil {
			return assertion{err.Error()}
		}
		if comparison.Match {
			return nil
		}
		select {
		case <-ctx.Done():
			return assertion{fmt.Sprintf("wait.screen %s: %v", u.Screen, ctx.Err())}
		case _, ok := <-e.device.Changes():
			if !ok {
				return fmt.Errorf("driver stopped")
			}
		}
	}
}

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
	return assertion{fmt.Sprintf("%s: %.6f%% changed exceeds %.6f%%", s.Name, comparison.Percent, percent)}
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

// expandField expands the references in the value of the expanding key. It
// is the engine's only expansion, so Word.Expands says exactly which values expand.
func (e *execution) expandField(key, value string) string {
	_ = key // K030 matches the literal keys of every call against Word.Expands.
	return e.vars.Expand(value)
}

// resolvePath resolves an expanded path field with its kind's resolver.
func (e *execution) resolvePath(field, kind, path string) (string, error) {
	resolved, err := e.vars.Path(kind, path)
	if err != nil {
		return "", fmt.Errorf("%s %w", field, err)
	}
	return resolved, nil
}

// resolveProbe expands the probe's file and text and resolves the file in the scenario workdir.
func (e *execution) resolveProbe(p spec.Probe) (spec.Probe, error) {
	file, err := e.resolvePath(p.Scope+".file", "workdir_file", e.expandField("file", p.Path))
	if err != nil {
		return p, err
	}
	p.Path = file
	p.Equals = e.expandField("equals", p.Equals)
	return p, nil
}

func (e *execution) wait(ctx context.Context, w spec.Wait, t *Trace) error {
	c := w.Condition()
	t.Reason = reason(c)
	switch c {
	case spec.ConditionStable:
		return e.stable(ctx, w.Settle())
	case spec.ConditionFile:
		p, err := e.resolveProbe(w.Probe())
		if err != nil {
			return err
		}
		_, err = waitFile(ctx, p)
		return err
	case spec.ConditionScreen:
		return e.awaitScreen(ctx, w, nil)
	default:
		return waitDuration(ctx, w.Delay.Or(0))
	}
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
	default:
		return "stable"
	}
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
