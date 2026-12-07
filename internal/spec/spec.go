// Package spec parses, validates and formats kago specs and holds their vocabulary.
package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/parser"
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
)

// Spec is one versioned YAML suite.
type Spec struct {
	// Version selects the schema.
	Version string
	// Suite labels the suite.
	Suite Suite
	// App supplies the default launch configuration.
	App App
	// Settling configures automatic waits following input.
	Settling Settling
	// Threshold supplies default comparison thresholds.
	Threshold Threshold
	// Scenarios lists isolated executions.
	Scenarios []Scenario
	// Path identifies the source file.
	Path string
}

// Suite labels a set of scenarios.
type Suite struct {
	// Name is the report label.
	Name string
}

// App configures one application launch.
type App struct {
	// WindowTitle filters initial and replacement subjects by a Go regular expression.
	WindowTitle string
	// Timeout bounds each driver startup, window, input and capture operation.
	Timeout Duration
	// Command is tokenized and executed directly, as atago's run.command, unless Shell is set.
	Command string
	// Shell runs Command through /bin/sh -c when true; nil leaves it to the suite.
	Shell *bool
	// Env overrides environment entries.
	Env map[string]string
	// Cwd is relative to the scenario workdir unless absolute.
	Cwd string
	// Size is the logical client width and height.
	Size []int
	// Ready is an optional readiness probe before steps begin.
	Ready *Ready
	// Quit asks the application to exit cleanly when the scenario ends.
	Quit *Quit
	// Fixtures are written into the scenario workdir before launch.
	Fixtures []Fixture
}

// Ready is atago's service readiness probe on a file: ready once the file
// exists and is non-empty, or holds Equals, for StableFor without interruption.
type Ready struct {
	// File is relative to the scenario workdir.
	File string
	// Equals is compared with CRLF read as LF and one trailing newline ignored on both sides.
	Equals string
	// StableFor is how long the file must stay ready without interruption.
	StableFor Duration
	// Timeout bounds the wait.
	Timeout Duration
}

// Quit is a clean exit protocol: kago creates File and waits up to Timeout
// for the application to exit.
type Quit struct {
	// File is relative to the scenario workdir.
	File string
	// Timeout bounds the wait for the exit.
	Timeout Duration
}

// Fixture is atago's fixture: a file written into the scenario workdir from
// inline Content or copied From a file beside the spec.
type Fixture struct {
	// Path is relative to the scenario workdir.
	Path string `json:"path"`
	// Content is the inline text of the file.
	Content string `json:"content,omitempty"`
	// From is a source file relative to the spec directory unless absolute.
	From string `json:"from,omitempty"`
}

// Settling configures the quiet interval and deadline.
type Settling struct {
	// Masks ignores changes within client rectangles during stabilization.
	Masks [][]int
	// StableFor is the minimum interval without unmasked pixel changes.
	StableFor Duration
	// Timeout bounds an unstable application.
	Timeout Duration
	// AfterInput disables automatic waiting only when explicitly false.
	AfterInput *bool
}

// Threshold uses an absolute channel delta and a changed-pixel percentage.
type Threshold struct {
	// Channel is the largest permitted RGB channel delta.
	Channel *int `json:"channel,omitempty"`
	// Percent is the largest permitted changed-pixel percentage.
	Percent *float64 `json:"percent,omitempty"`
}

// Repeat executes its steps Count times.
type Repeat struct {
	// Count is the number of iterations, from one through 1000.
	Count int `json:"count"`
	// Steps contains the actions in each iteration.
	Steps []Step `json:"steps"`
}

// Assert contains machine-independent scenario assertions.
type Assert struct {
	// RSSGrowth compares the first and last samples of one repeated measurement.
	RSSGrowth *RSSGrowth
}

// RSSGrowth bounds relative resident memory growth.
type RSSGrowth struct {
	// Measure names the repeated measurement whose memory samples are compared.
	Measure string
	// AtMost is the maximum last-to-first RSS ratio.
	AtMost float64
}

// Scenario runs its steps in a fresh work directory and display.
type Scenario struct {
	// Settling overrides, key by key, the suite settling.
	Settling *Settling
	// Assert holds relative assertions evaluated after the steps.
	Assert *Assert
	// Name is a unique filesystem-safe identifier within the suite.
	Name string
	// App overrides, key by key, the suite launch configuration.
	App *App
	// Steps contains ordered actions.
	Steps []Step
}

// Step holds exactly one action plus optional input modifiers.
type Step struct {
	// Window selects subject or active for this step; omission always returns to the subject.
	Window driver.Window `json:"window,omitempty"`
	// Measure names input completion latency and resident-memory samples.
	Measure string `json:"measure,omitempty"`
	// Repeat executes a nested sequence a bounded number of times.
	Repeat *Repeat `json:"repeat,omitempty"`
	// AfterInput overrides automatic stabilization for this input action.
	AfterInput *bool `json:"after_input,omitempty"`
	// StableFor overrides the settling quiet interval after this input.
	StableFor Duration `json:"stable_for,omitzero"`

	// Key sends a named key or chord.
	Key *string `json:"key,omitempty"`
	// Type sends literal text.
	Type *string `json:"type,omitempty"`
	// Click presses the primary button at a client point.
	Click []int `json:"click,omitempty"`
	// Button selects left, right or middle for click.
	Button driver.Button `json:"button,omitempty"`
	// Times presses the button once or twice in one click sequence; 2 is a double click.
	Times int `json:"times,omitempty"`
	// Move moves the isolated pointer.
	Move []int `json:"move,omitempty"`
	// Drag holds the primary button between two points.
	Drag []int `json:"drag,omitempty"`
	// Wheel sends notches at a client point.
	Wheel []int `json:"wheel,omitempty"`
	// Mods holds modifier keys during a pointer action.
	Mods []driver.Modifier `json:"mods,omitempty"`
	// Wait selects one waiting contract.
	Wait *Wait `json:"wait,omitempty"`
	// Shot compares or approves a frame.
	Shot *Shot `json:"shot,omitempty"`
}

// Shot identifies a baseline and optional comparison overrides.
type Shot struct {
	// AllowBlank permits a uniform capture or an entirely transparent approved image.
	AllowBlank bool `json:"allow_blank,omitempty"`
	// Name identifies the approved PNG.
	Name string `json:"name,omitempty"`
	// Masks contains ignored [x,y,width,height] rectangles.
	Masks [][]int `json:"masks,omitempty"`
	// Threshold overrides suite comparison settings.
	Threshold Threshold `json:"threshold,omitempty"`
}

// Wait selects one condition and optional bounds.
type Wait struct {
	// Delay holds for an explicit positive duration.
	Delay Duration `json:"delay,omitzero"`
	// StableFor requests an interval without unmasked changes, or beside File how long the file must hold.
	StableFor Duration `json:"stable_for,omitzero"`
	// Screen selects an approved checkpoint to wait for.
	Screen string `json:"screen,omitempty"`
	// File waits until a workdir file exists and is non-empty, or equals Equals.
	File string `json:"file,omitempty"`
	// Equals is the text File must hold.
	Equals string `json:"equals,omitempty"`
	// Timeout bounds the selected condition.
	Timeout Duration `json:"timeout,omitzero"`
	// Masks excludes client rectangles from visual waiting.
	Masks [][]int `json:"masks,omitempty"`
}

var safeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

const (
	// maxNotches bounds one wheel action.
	maxNotches = 1000
	// maxRepeat bounds one repeat's executions.
	maxRepeat = 1000
	// maxDepth bounds repeat nesting.
	maxDepth = 8
	// maxExpanded bounds the steps of one scenario after repeats are expanded.
	maxExpanded         = 100000
	durationPattern     = `^\+?(([0-9]+(\.[0-9]*)?|\.[0-9]+)(ns|us|µs|μs|ms|s|m|h))+$`
	zeroDurationPattern = `^\+?(([0]+(\.[0]*)?|\.[0]+)(ns|us|µs|μs|ms|s|m|h))+$`
)

// Parse rejects malformed, unknown and invalid fields with source context.
func Parse(path string, data []byte) (*Spec, error) {
	spec, _, err := parse(path, data)
	return spec, err
}

// parse decodes and validates one spec and returns the source line of every object.
func parse(path string, data []byte) (*Spec, decoder, error) {
	var spec Spec
	tree, err := parser.ParseBytes(data, 0)
	if err != nil {
		return nil, nil, diag.Syntax.Errorf("%w", sourceError(path, err))
	}
	if len(tree.Docs) != 1 || tree.Docs[0].Body == nil {
		return nil, nil, diag.Syntax.Errorf("%s:1: exactly one YAML document is required", path)
	}
	lines := decoder{}
	if err := lines.node(tree.Docs[0].Body, reflect.ValueOf(&spec).Elem()); err != nil {
		return nil, nil, diag.Spec.Errorf("%s:%w", path, err)
	}
	spec.Path = path
	if err := spec.validate(); err != nil {
		return nil, nil, diag.Spec.Errorf("%s:%d: %w", path, lines.line(err), err)
	}
	return &spec, lines, nil
}

// Load reads and parses one spec and checks that every fixture source beside it can be read.
func Load(path string) (*Spec, error) {
	// #nosec G304 -- The caller supplies a local spec, baseline or artifact path to this file operation.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	spec, lines, err := parse(path, data)
	if err != nil {
		return nil, err
	}
	if err := spec.checkSources(); err != nil {
		return nil, diag.Spec.Errorf("%s:%d: %w", path, lines.line(err), err)
	}
	return spec, nil
}

// located attaches the decoded object an error is about, so the error can
// name the object's source line.
type located struct {
	object uintptr
	err    error
}

// Error returns the cause.
func (l located) Error() string { return l.err.Error() }

// Unwrap returns the cause.
func (l located) Unwrap() error { return l.err }

// at locates err at the decoded object that pointer addresses.
func at(pointer any, err error) error {
	if err == nil {
		return nil
	}
	return located{object: reflect.ValueOf(pointer).Pointer(), err: err}
}

// line returns the source line of the innermost object err is located at, or 1.
func (d decoder) line(err error) int {
	line := 1
	var l located
	for errors.As(err, &l) {
		if n, ok := d[l.object]; ok {
			line = n
		}
		err = l.err
	}
	return line
}

// checkSources rejects a fixture whose from cannot be read, resolved beside the spec.
func (s *Spec) checkSources() error {
	specdir := NewVariables("", s.Path, "")[builtinSpecdir]
	for _, scenario := range s.Scenarios {
		vars := Variables{builtinSpecdir: specdir, builtinScenario: scenario.Name}
		app := s.Resolve(scenario).App
		for i := range app.Fixtures {
			f := &app.Fixtures[i]
			if f.From == "" || len(vars.unresolved(f.From)) > 0 {
				continue
			}
			from, err := resolvers["spec_file"](specdir, vars.Expand(f.From))
			if err == nil {
				err = readable(from)
			}
			if err != nil {
				return at(f, fmt.Errorf("%s: fixtures[].from %q beside the spec: %w", scenario.Name, f.From, err))
			}
		}
	}
	return nil
}

// readable rejects a path that is not a readable regular file; the error
// names the reason without the path.
func readable(path string) error {
	// #nosec G304 -- The spec names the fixture source to copy.
	file, err := os.Open(path)
	var failed *fs.PathError
	if errors.As(err, &failed) {
		return failed.Err
	}
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("is not a regular file")
	}
	return err
}

// validate checks rules relating two or more fields; single values were checked by their kind while decoding.
func (s *Spec) validate() error {
	if err := validateSettling(s.Settling); err != nil {
		return at(&s.Settling, err)
	}
	names := map[string]bool{}
	for i := range s.Scenarios {
		scenario := &s.Scenarios[i]
		if names[scenario.Name] {
			return at(scenario, fmt.Errorf("duplicate scenario name %q", scenario.Name))
		}
		names[scenario.Name] = true
		r := s.Resolve(*scenario)
		app, settling := any(&s.App), any(&s.Settling)
		if scenario.App != nil {
			app = scenario.App
		}
		if scenario.Settling != nil {
			settling = scenario.Settling
		}
		if err := validateApp(r.App); err != nil {
			return fmt.Errorf("%s: %w", scenario.Name, at(app, err))
		}
		if err := checkHold("settling", r.Settling.Quiet, r.Settling.Timeout); err != nil {
			return fmt.Errorf("%s: %w", scenario.Name, at(settling, err))
		}
		if err := validateScenarioSteps(*scenario, r.App, r.Settling); err != nil {
			return fmt.Errorf("%s: %w", scenario.Name, at(scenario, err))
		}
	}
	return nil
}

func validateApp(a App) error {
	if a.Command == "" {
		return fmt.Errorf("app.command is required")
	}
	if a.Size == nil {
		return fmt.Errorf("app.size is required")
	}
	if err := checkCommand(a.Command, a.RunsInShell()); err != nil {
		return err
	}
	if a.Ready != nil {
		p := a.Ready.Probe()
		if err := checkHold("app.ready", p.Hold, p.Timeout); err != nil {
			return at(a.Ready, err)
		}
	}
	for i := range a.Fixtures {
		if f := &a.Fixtures[i]; f.Content != "" && f.From != "" {
			return at(f, fmt.Errorf("fixture %s sets both content and from; set exactly one source", f.Path))
		}
	}
	return nil
}

func validateSettling(s Settling) error {
	r := s.Settle()
	return checkHold("settling", r.Quiet, r.Timeout)
}

func validateStep(step *Step, app App, settling Settle) error {
	return at(step, validateStepFields(*step, app, settling))
}

func validateStepFields(s Step, app App, settling Settle) error {
	if s.Repeat != nil && s.Window != "" {
		return fmt.Errorf("window belongs on individual repeated steps")
	}
	input := s.Input()
	if s.Measure != "" && input.Kind == "" {
		return fmt.Errorf("measure requires input")
	}
	if s.AfterInput != nil && input.Kind == "" {
		return fmt.Errorf("after_input requires input")
	}
	if s.overridesQuiet() && input.Kind == "" {
		return fmt.Errorf("stable_for on a step requires input")
	}
	if s.overridesQuiet() && s.AfterInput != nil && !*s.AfterInput {
		return fmt.Errorf("stable_for on a step sets the quiet interval of its automatic settling, which after_input: false turns off")
	}
	if settling.Of(s).Quiet > settling.Timeout {
		return fmt.Errorf("stable_for on a step exceeds settling.timeout")
	}
	if len(s.Mods) > 0 && !input.Kind.Pointer() {
		return fmt.Errorf("mods require click, move, drag or wheel; hold modifiers of a key in its chord, as in key: ctrl-a")
	}
	if input.Kind.Pointer() {
		if err := validatePoints(input.Points, app); err != nil {
			return err
		}
	}
	if (s.Button != "" || s.Times != 0) && s.Click == nil {
		return fmt.Errorf("button and times require click")
	}
	if s.Wait != nil {
		return at(s.Wait, validateWait(*s.Wait))
	}
	return nil
}

// validatePoints keeps every input position inside the client area; a wheel's third value counts notches.
func validatePoints(points []int, app App) error {
	n := len(points)
	if n == 3 {
		n = 2
	}
	for i := range n {
		if points[i] >= app.Size[i%2] {
			return fmt.Errorf("input coordinate outside client area")
		}
	}
	return nil
}

func sourceError(path string, err error) error {
	var located yaml.Error
	if errors.As(err, &located) && located.GetToken() != nil {
		return fmt.Errorf("%s:%d: %w", path, located.GetToken().Position.Line, err)
	}
	return fmt.Errorf("%s:1: %w", path, err)
}

func validateMasks(masks [][]int) error {
	for _, r := range masks {
		if len(r) != 4 || r[0] < 0 || r[1] < 0 || r[2] <= 0 || r[3] <= 0 {
			return fmt.Errorf("mask requires nonnegative x,y and positive width,height")
		}
	}
	return nil
}

func validateWait(w Wait) error {
	c := w.Condition()
	if w.Equals != "" && c != ConditionFile {
		return fmt.Errorf("wait.equals requires wait.file")
	}
	if len(w.Masks) > 0 && c != ConditionStable && c != ConditionScreen {
		return fmt.Errorf("wait.masks require wait.stable_for alone or wait.screen")
	}
	switch c {
	case ConditionDelay:
		if !w.Timeout.IsZero() {
			return fmt.Errorf("wait.delay takes no wait.timeout; a fixed wait cannot time out")
		}
	case ConditionFile:
		p := w.Probe()
		return checkHold("wait", p.Hold, p.Timeout)
	case ConditionStable:
		r := w.Settle()
		return checkHold("wait", r.Quiet, r.Timeout)
	}
	return nil
}

// checkHold rejects a hold longer than the deadline of the same scope.
func checkHold(scope string, stableFor, timeout time.Duration) error {
	if stableFor > timeout {
		return fmt.Errorf("%s.stable_for exceeds %s.timeout", scope, scope)
	}
	return nil
}

// Condition names the one condition a wait selects.
type Condition string

// The conditions of a wait.
const (
	// ConditionDelay holds for a fixed duration.
	ConditionDelay Condition = "delay"
	// ConditionStable waits for unmasked pixels to stay unchanged.
	ConditionStable Condition = "stable_for"
	// ConditionScreen waits for an approved image.
	ConditionScreen Condition = "screen"
	// ConditionFile waits for a workdir file to hold.
	ConditionFile Condition = "file"
)

// Condition returns the condition the wait selects; decoding guarantees
// exactly one, and stable_for beside file qualifies the file.
func (w Wait) Condition() Condition {
	switch {
	case w.File != "":
		return ConditionFile
	case w.Screen != "":
		return ConditionScreen
	case !w.Delay.IsZero():
		return ConditionDelay
	default:
		return ConditionStable
	}
}

func checkIdentifier(v reflect.Value) error {
	if !safeName.MatchString(v.String()) {
		return fmt.Errorf("invalid name %q", v.String())
	}
	return nil
}

func checkSize(v reflect.Value) error {
	size := v.Interface().([]int)
	if len(size) != 2 || driver.CheckSize(size[0], size[1]) != nil {
		return fmt.Errorf("app.size requires dimensions in 1..%d and at most %d pixels", driver.MaxSide, driver.MaxPixels)
	}
	return nil
}

func checkWheel(v reflect.Value) error {
	if err := coordinates(3, 2)(v); err != nil {
		return err
	}
	if n := v.Index(2).Int(); n < -maxNotches || n > maxNotches {
		return fmt.Errorf("wheel notches exceed 1000")
	}
	return nil
}

// CheckComparison rejects a channel delta, percentage or mask a spec could not
// hold, with the messages decoding reports for them.
func CheckComparison(channel int, percent float64, masks [][]int) error {
	return errors.Join(checkChannel(channel), checkPercent(percent), validateMasks(masks))
}

func checkChannel(channel int) error {
	if channel < 0 || channel > 255 {
		return fmt.Errorf("must be in 0..255")
	}
	return nil
}

func checkPercent(percent float64) error {
	if !(percent >= 0 && percent <= 100) {
		return fmt.Errorf("must be in 0..100")
	}
	return nil
}

// validateScenarioSteps checks rules spanning steps: repeat bounds, unique shots, measurement namespaces and completions.
func validateScenarioSteps(s Scenario, app App, settling Settle) error {
	measures := map[string]int{}
	shots := map[string]bool{}
	err := walkSteps(s.Steps, func(step *Step, times int) error {
		if err := validateStep(step, app, settling); err != nil {
			return err
		}
		if step.Shot != nil {
			if shots[step.Shot.Name] {
				return at(step, fmt.Errorf("duplicate shot %s", step.Shot.Name))
			}
			shots[step.Shot.Name] = true
		}
		if step.Measure != "" {
			measures[step.Measure] += times
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := validateMeasurementWaits(s.Steps, settling); err != nil {
		return err
	}
	if _, err := metricNames(s); err != nil {
		return err
	}
	if s.Assert != nil && (s.Assert.RSSGrowth == nil || measures[s.Assert.RSSGrowth.Measure] < 2) {
		return at(s.Assert, fmt.Errorf("rss_growth.measure must name a measure that runs at least twice"))
	}
	return nil
}

// walkSteps visits every authored step once with the number of times it executes,
// enforcing repeat nesting and the expanded step limit.
func walkSteps(steps []Step, visit func(*Step, int) error) error {
	total := 0
	var walk func([]Step, int, int) error
	walk = func(steps []Step, times, depth int) error {
		for i := range steps {
			step := &steps[i]
			if err := visit(step, times); err != nil {
				return err
			}
			r := step.Repeat
			if r == nil {
				total += times
				if total > maxExpanded {
					return at(step, fmt.Errorf("more than %d expanded steps", maxExpanded))
				}
				continue
			}
			if depth >= maxDepth || times > maxExpanded/r.Count {
				return at(step, fmt.Errorf("repeat requires depth <= %d and <= %d expanded steps", maxDepth, maxExpanded))
			}
			if err := walk(r.Steps, times*r.Count, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(steps, 1, 0)
}

// ExpandRepeats lists the steps in execution order with every repeat unrolled.
func ExpandRepeats(steps []Step) []Step {
	refs := expandedRefs(steps)
	result := make([]Step, len(refs))
	for i, step := range refs {
		result[i] = *step
	}
	return result
}

// expandedRefs lists the authored steps in execution order with every repeat unrolled.
func expandedRefs(steps []Step) []*Step {
	var result []*Step
	for i := range steps {
		step := &steps[i]
		if step.Repeat == nil {
			result = append(result, step)
			continue
		}
		for range step.Repeat.Count {
			result = append(result, expandedRefs(step.Repeat.Steps)...)
		}
	}
	return result
}

// FollowingWait returns the condition wait completing a measured input at index.
func FollowingWait(steps []Step, index int) *Wait {
	if index+1 < len(steps) {
		w := steps[index+1].Wait
		if w != nil && w.Condition() != ConditionDelay {
			return w
		}
	}
	return nil
}

func validateMeasurementWaits(authored []Step, settling Settle) error {
	refs := expandedRefs(authored)
	steps := ExpandRepeats(authored)
	for i, step := range steps {
		if step.Measure != "" && FollowingWait(steps, i) != nil && (step.Window == driver.Active) != (steps[i+1].Window == driver.Active) {
			return at(refs[i], fmt.Errorf("measured input and its completion wait must select the same window"))
		}
		if step.Measure != "" && FollowingWait(steps, i) == nil && !settling.After(step) {
			return at(refs[i], fmt.Errorf("measure requires a following condition wait or automatic settling"))
		}
		if step.Measure != "" && FollowingWait(steps, i) != nil && step.overridesQuiet() {
			return at(refs[i], fmt.Errorf("stable_for on a measured input is unused: the following wait completes it"))
		}
	}
	return nil
}

// Defaults applied when a spec omits a value; the JSON Schema publishes the same constants.
const (
	defaultTimeout       = driver.DefaultOperationTimeout
	defaultSettleTimeout = 10 * time.Second
	defaultStableFor     = 100 * time.Millisecond
	defaultReadyTimeout  = 5 * time.Second
	defaultQuitTimeout   = 10 * time.Second
	defaultChannel       = 40
	defaultPercent       = 0.05
)

// defaults lists the schema default of each omitted key by scope.
var defaults = map[string]map[string]any{
	"App":       {"timeout": defaultTimeout, "shell": false},
	"Ready":     {"timeout": defaultReadyTimeout},
	"Quit":      {"timeout": defaultQuitTimeout},
	"Settling":  {"stable_for": defaultStableFor, "timeout": defaultSettleTimeout, "after_input": true},
	"Threshold": {"channel": defaultChannel, "percent": defaultPercent},
	"Step":      {"button": "left", "times": 1},
	"Shot":      {"allow_blank": false},
}

// Defaults returns the schema default of each omitted key, by scope and key.
func Defaults() map[string]map[string]any {
	out := map[string]map[string]any{}
	for scope, keys := range defaults {
		out[scope] = maps.Clone(keys)
	}
	return out
}

// Duration is a positive Go duration as written in a spec; the zero value means omitted.
type Duration struct {
	text  string
	value time.Duration
}

var durationType = reflect.TypeFor[Duration]()

// ParseDuration accepts a positive Go duration and keeps its spelling.
func ParseDuration(text string) (Duration, error) {
	d, err := time.ParseDuration(text)
	if err != nil || d <= 0 {
		return Duration{}, fmt.Errorf("invalid positive duration %q", text)
	}
	return Duration{text: text, value: d}, nil
}

// IsZero reports an omitted duration.
func (d Duration) IsZero() bool { return d.value == 0 }

// Or returns the duration, or fallback when it was omitted.
func (d Duration) Or(fallback time.Duration) time.Duration {
	if d.IsZero() {
		return fallback
	}
	return d.value
}

// String returns the spelling written in the spec.
func (d Duration) String() string { return d.text }

// MarshalJSON writes the spelling written in the spec.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.text) }

// UnmarshalJSON reads a spelling written by MarshalJSON, so report.json decodes into Result.
func (d *Duration) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	parsed, err := ParseDuration(text)
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

// Settle is automatic settling with every default applied.
type Settle struct {
	// Quiet is the interval without unmasked pixel changes that ends settling.
	Quiet time.Duration
	// Timeout bounds settling.
	Timeout time.Duration
	// Masks excludes client rectangles from the comparison.
	Masks [][]int
	// AfterInput reports whether input is followed by settling.
	AfterInput bool
}

// Settle applies the settling defaults.
func (s Settling) Settle() Settle {
	return Settle{Quiet: s.StableFor.Or(defaultStableFor), Timeout: s.Timeout.Or(defaultSettleTimeout), Masks: s.Masks, AfterInput: s.AfterInput == nil || *s.AfterInput}
}

// After reports whether the step's input is followed by automatic settling.
func (s Settle) After(step Step) bool {
	if step.AfterInput != nil {
		return *step.AfterInput
	}
	return s.AfterInput
}

// Input is the driver input the step sends; its Kind is empty for a wait or shot.
func (s Step) Input() driver.Input {
	in := driver.Input{Modifiers: s.Mods, Button: s.Button, Count: s.Times}
	if s.Key != nil {
		in.Kind = driver.Key
		in.Text = *s.Key
	}
	if s.Type != nil {
		in.Kind = driver.Type
		in.Text = *s.Type
	}
	for _, v := range []struct {
		kind driver.InputKind
		p    []int
	}{{driver.Click, s.Click}, {driver.Move, s.Move}, {driver.Drag, s.Drag}, {driver.Wheel, s.Wheel}} {
		if v.p != nil {
			in.Kind = v.kind
			in.Points = v.p
		}
	}
	return in
}

// overridesQuiet reports whether the step sets its own settling quiet interval.
func (s Step) overridesQuiet() bool { return !s.StableFor.IsZero() }

// Of is the settling after the step's input: the step's stable_for replaces the quiet interval.
func (s Settle) Of(step Step) Settle {
	s.Quiet = step.StableFor.Or(s.Quiet)
	return s
}

// Settle is the visual condition of a stable wait.
func (w Wait) Settle() Settle {
	return Settle{Quiet: w.StableFor.Or(defaultStableFor), Timeout: w.Timeout.Or(defaultSettleTimeout), Masks: w.Masks}
}

// Probe is a file condition with every default applied: app.ready or a file
// wait. An empty equals accepts any non-empty content.
type Probe struct {
	// Scope names the key that declared the probe, app.ready or wait, for messages.
	Scope string
	// Path is the file the probe reads.
	Path string
	// Equals is the text the file must hold; empty accepts any non-empty content.
	Equals string
	// Hold is how long the file must hold without interruption.
	Hold time.Duration
	// Timeout bounds the wait.
	Timeout time.Duration
}

// Probe is the file condition of app.ready.
func (r Ready) Probe() Probe {
	return Probe{Scope: "app.ready", Path: r.File, Equals: r.Equals, Hold: r.StableFor.Or(0), Timeout: r.Timeout.Or(defaultReadyTimeout)}
}

// Probe is the file condition of a file wait.
func (w Wait) Probe() Probe {
	return Probe{Scope: "wait", Path: w.File, Equals: w.Equals, Hold: w.StableFor.Or(0), Timeout: w.Timeout.Or(defaultReadyTimeout)}
}

// Resolved is one scenario's effective launch, settling and readiness probe.
type Resolved struct {
	// App is the suite app with the scenario's keys written over it.
	App App
	// Timeout bounds each driver operation.
	Timeout time.Duration
	// Settling is the scenario's automatic settling.
	Settling Settle
	// Probe is app.ready, or nil without it.
	Probe *Probe
}

// ScreenDeadline bounds a screen wait.
func (w Wait) ScreenDeadline() time.Duration { return w.Timeout.Or(defaultSettleTimeout) }

// Deadline bounds the wait for the application's exit after kago created the quit file.
func (q Quit) Deadline() time.Duration { return q.Timeout.Or(defaultQuitTimeout) }

// Resolve applies scenario overrides and defaults; validation guarantees an
// app with a command and a size.
func (s *Spec) Resolve(scenario Scenario) Resolved {
	r := Resolved{App: overlay(s.App, scenario.App), Settling: overlay(s.Settling, scenario.Settling).Settle()}
	r.Timeout = r.App.Timeout.Or(defaultTimeout)
	if r.App.Ready != nil {
		p := r.App.Ready.Probe()
		r.Probe = &p
	}
	return r
}

// checkEnvironment checks the guarded fields of one scenario: app.command
// unless it runs through the shell, app.cwd and every type step.
func (s *Spec) checkEnvironment(scenario Scenario) error {
	app := s.Resolve(scenario).App
	if err := checkEnvironment("app.command", app.Command, app.RunsInShell()); err != nil {
		return err
	}
	if err := checkEnvironment("app.cwd", app.Cwd, false); err != nil {
		return err
	}
	return walkSteps(scenario.Steps, func(step *Step, _ int) error {
		if step.Type == nil {
			return nil
		}
		return checkEnvironment("type", *step.Type, false)
	})
}

// overlay returns base with every key the override wrote replaced; a written
// list, map or object replaces the suite's whole value.
func overlay[object App | Settling](base object, override *object) object {
	if override == nil {
		return base
	}
	out := reflect.ValueOf(&base).Elem()
	over := reflect.ValueOf(override).Elem()
	for i := range over.NumField() {
		if !over.Field(i).IsZero() {
			out.Field(i).Set(over.Field(i))
		}
	}
	return base
}

// RunsInShell reports whether the command runs through the shell.
func (a App) RunsInShell() bool { return a.Shell != nil && *a.Shell }

// CheckRun rejects scenario names and metric names that repeat across the
// specs of one run, and guarded ${env:NAME} references to unset variables.
func CheckRun(specs []*Spec) error {
	names := map[string]bool{}
	metrics := map[string]bool{}
	for _, spec := range specs {
		for _, s := range spec.Scenarios {
			if err := spec.checkEnvironment(s); err != nil {
				return diag.UnsetEnvironment.Errorf("%s: %s: %w", spec.Path, s.Name, err)
			}
			if names[s.Name] {
				return diag.Spec.Errorf("%s:1: scenario names must be unique across this run: %s", spec.Path, s.Name)
			}
			names[s.Name] = true
			identifiers, err := metricNames(s)
			if err != nil {
				return diag.Spec.Errorf("%s:1: %w", spec.Path, err)
			}
			for _, name := range identifiers {
				if metrics[name] {
					return diag.Spec.Errorf("%s:1: duplicate metric name %q", spec.Path, name)
				}
				metrics[name] = true
			}
		}
	}
	return nil
}

var metricPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)

// metricNames returns the complete namespace and rejects normalization collisions.
func metricNames(scenario Scenario) ([]string, error) {
	names := []string{MetricName(scenario.Name, "rss_end")}
	err := walkSteps(scenario.Steps, func(step *Step, _ int) error {
		if step.Measure == "" {
			return nil
		}
		if strings.HasPrefix(step.Measure, strings.ToLower(scenario.Name)) {
			return at(step, fmt.Errorf("measure %q must not start with its scenario name %q", step.Measure, scenario.Name))
		}
		names = append(names, MetricName(scenario.Name, step.Measure), MetricName(scenario.Name, step.Measure)+".rss")
		return nil
	})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, name := range names {
		if !metricPattern.MatchString(name) || seen[name] {
			return nil, fmt.Errorf("invalid or duplicate metric name %q", name)
		}
		seen[name] = true
	}
	return names, nil
}

// MetricName qualifies a scenario-local label with its scenario.
func MetricName(scenario, label string) string { return strings.ToLower(scenario) + "." + label }

// Thresholds applies the suite and shot overrides to the default channel and percent.
func Thresholds(base, override Threshold) (int, float64) {
	channel, percent := defaultChannel, defaultPercent
	for _, t := range []Threshold{base, override} {
		if t.Channel != nil {
			channel = *t.Channel
		}
		if t.Percent != nil {
			percent = *t.Percent
		}
	}
	return channel, percent
}

// Holds reports whether content satisfies the probe: equal to equals with
// CRLF read as LF and one trailing newline ignored, or non-empty when equals is empty.
func (p Probe) Holds(content string) bool {
	if p.Equals == "" {
		return content != ""
	}
	fold := func(s string) string { return strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n") }
	return fold(content) == fold(p.Equals)
}
