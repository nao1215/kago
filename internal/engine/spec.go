// Package engine loads and executes platform-independent GUI scenarios.
package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/parser"
	"github.com/nao1215/kago/internal/diag"
)

// Spec is one versioned YAML suite.
type Spec struct {
	// Version selects the schema.
	Version string `json:"version,omitempty"`
	// Suite labels the suite.
	Suite Suite `json:"suite,omitempty"`
	// App supplies the default launch configuration.
	App App `json:"app,omitempty"`
	// Stable configures automatic waits following input.
	Stable Stability `json:"settling,omitempty"`
	// Compare supplies default comparison thresholds.
	Compare Threshold `json:"threshold,omitempty"`
	// Scenarios lists isolated executions.
	Scenarios []Scenario `json:"scenarios,omitempty"`
	// Path identifies the source file.
	Path string `json:"-"`
}

// Suite labels a set of scenarios.
type Suite struct {
	// Name is the report label.
	Name string `json:"name,omitempty"`
}

// App configures one application launch.
type App struct {
	// WindowTitle filters initial and replacement subjects by a Go regular expression.
	WindowTitle string `json:"window_title,omitempty"`
	// Timeout bounds each driver startup, window, input and capture operation; the default is 30s.
	Timeout string `json:"timeout,omitempty"`
	// Command names an executable without shell expansion.
	Command string `json:"command,omitempty"`
	// Args contains literal arguments.
	Args []string `json:"args,omitempty"`
	// Env overrides environment entries.
	Env map[string]string `json:"env,omitempty"`
	// Cwd is relative to the spec directory unless absolute.
	Cwd string `json:"cwd,omitempty"`
	// Size is the logical client width and height.
	Size []int `json:"size,omitempty"`
	// Ready is an optional application signal before steps begin.
	Ready *Signal `json:"signal,omitempty"`
	// CopyFiles maps work-relative destinations to source files relative to the spec.
	CopyFiles map[string]string `json:"copy_files,omitempty"`
	// Files creates text files within the scenario work directory.
	Files map[string]string `json:"files,omitempty"`
}

// Signal describes a file whose complete content must remain equal to Value.
type Signal struct {
	// File locates the application signal.
	File string `json:"file,omitempty"`
	// Value is compared after trimming surrounding whitespace.
	Value string `json:"value,omitempty"`
	// Duration is the uninterrupted hold time.
	Duration string `json:"duration,omitempty"`
	// Timeout bounds the wait.
	Timeout string `json:"timeout,omitempty"`
}

// Stability configures the quiet interval and deadline.
type Stability struct {
	// Masks ignores changes within client rectangles during stabilization.
	Masks [][]int `json:"masks,omitempty"`
	// Quiet is the minimum interval without unmasked pixel changes.
	Quiet string `json:"quiet,omitempty"`
	// Timeout bounds an unstable application.
	Timeout string `json:"timeout,omitempty"`
	// AfterInput disables automatic waiting only when explicitly false.
	AfterInput *bool `json:"after_input,omitempty"`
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
	// Count is the number of executions, from one through 1000.
	Count int `json:"count"`
	// Steps contains the actions in each iteration.
	Steps []Step `json:"steps"`
}

// Expect contains machine-independent scenario assertions.
type Expect struct {
	// RSSGrowth compares the first and last samples of one repeated measurement.
	RSSGrowth *RSSGrowth `json:"rss_growth,omitempty"`
}

// RSSGrowth bounds relative resident memory growth.
type RSSGrowth struct {
	// After identifies a repeated measurement.
	After string `json:"after"`
	// AtMost is the maximum last-to-first RSS ratio.
	AtMost float64 `json:"at_most"`
}

// Scenario runs its steps in a fresh work directory and display.
type Scenario struct {
	// Stable replaces suite settling when this scenario needs a different visual condition.
	Stable *Stability `json:"settling,omitempty"`
	// Expect holds relative assertions evaluated after the steps.
	Expect *Expect `json:"expect,omitempty"`
	// Name is a unique filesystem-safe identifier within the suite.
	Name string `json:"name,omitempty"`
	// App replaces the suite launch configuration when present.
	App *App `json:"app,omitempty"`
	// Steps contains ordered actions.
	Steps []Step `json:"steps,omitempty"`
}

// Step holds exactly one action plus optional input modifiers.
type Step struct {
	// Window selects subject or active for this step; omission always returns to the subject.
	Window string `json:"window,omitempty"`
	// Measure names input completion latency and resident-memory samples.
	Measure string `json:"measure,omitempty"`
	// Repeat executes a nested sequence a bounded number of times.
	Repeat *Repeat `json:"repeat,omitempty"`
	// AfterInput overrides automatic stabilization for this input action.
	AfterInput *bool `json:"after_input,omitempty"`

	// Key sends a named key or chord.
	Key *string `json:"key,omitempty"`
	// Type sends literal text.
	Type *string `json:"type,omitempty"`
	// Click presses the primary button at a client point.
	Click []int `json:"click,omitempty"`
	// Button selects left, right or middle for click.
	Button string `json:"button,omitempty"`
	// Count selects the number of clicks.
	Count int `json:"count,omitempty"`
	// Move moves the isolated pointer.
	Move []int `json:"move,omitempty"`
	// Drag holds the primary button between two points.
	Drag []int `json:"drag,omitempty"`
	// Wheel sends notches at a client point.
	Wheel []int `json:"wheel,omitempty"`
	// Modifiers holds keys during pointer input.
	Modifiers []string `json:"modifiers,omitempty"`
	// Wait selects one waiting contract.
	Wait *Wait `json:"wait,omitempty"`
	// Shot compares or approves a frame.
	Shot *Shot `json:"shot,omitempty"`
}

// Shot identifies a baseline and optional comparison overrides.
type Shot struct {
	// AllowBlank explicitly permits uniform or entirely transparent checkpoint images.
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
	// For holds for an explicit positive duration.
	For string `json:"for,omitempty"`
	// Stable requests an interval without unmasked changes.
	Stable string `json:"stable,omitempty"`
	// Ready waits for the application's configured signal.
	Ready bool `json:"ready,omitempty"`
	// Screen selects an approved checkpoint to wait for.
	Screen string `json:"screen,omitempty"`
	// Timeout bounds the selected condition.
	Timeout string `json:"timeout,omitempty"`
	// Masks excludes client rectangles from visual waiting.
	Masks [][]int `json:"masks,omitempty"`
}

var safeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

const (
	// maxSide is the largest client width or height in logical pixels.
	maxSide = 8192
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
	var spec Spec
	tree, err := parser.ParseBytes(data, 0)
	if err != nil {
		return nil, diag.Syntax.Errorf("%w", sourceError(path, err))
	}
	if len(tree.Docs) != 1 || tree.Docs[0].Body == nil {
		return nil, diag.Syntax.Errorf("%s:1: exactly one YAML document is required", path)
	}
	if err := decodeNode(tree.Docs[0].Body, reflect.ValueOf(&spec).Elem()); err != nil {
		return nil, diag.Spec.Errorf("%s:%w", path, err)
	}
	spec.Path = path
	if err := spec.validate(); err != nil {
		return nil, diag.Spec.Errorf("%s:1: %w", path, err)
	}
	return &spec, nil
}

// Load reads and parses one spec.
func Load(path string) (*Spec, error) {
	// #nosec G304 -- The caller supplies a local spec, baseline or artifact path to this file operation.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(path, data)
}

// validate checks rules relating two or more fields; single values were checked by their kind while decoding.
func (s *Spec) validate() error {
	if err := validateStability(s.Stable); err != nil {
		return err
	}
	names := map[string]bool{}
	for _, scenario := range s.Scenarios {
		if !safeName.MatchString(scenario.Name) || names[scenario.Name] {
			return fmt.Errorf("invalid or duplicate scenario name %q", scenario.Name)
		}
		names[scenario.Name] = true
		app := s.App
		if scenario.App != nil {
			app = *scenario.App
		}
		if err := validateApp(app); err != nil {
			return fmt.Errorf("%s: %w", scenario.Name, err)
		}
		settling := s.Stable
		if scenario.Stable != nil {
			settling = *scenario.Stable
		}
		if err := validateStability(settling); err != nil {
			return err
		}
		if err := validateScenarioSteps(scenario, app, settling); err != nil {
			return fmt.Errorf("%s: %w", scenario.Name, err)
		}
	}
	return nil
}

func validateApp(a App) error {
	if a.Command == "" {
		return fmt.Errorf("app.command is required")
	}
	if a.Ready != nil {
		hold, _ := duration(a.Ready.Duration, 100*time.Millisecond)
		limit, _ := duration(a.Ready.Timeout, 60*time.Second)
		if hold > limit {
			return fmt.Errorf("ready duration exceeds timeout")
		}
	}
	return nil
}

func parseDuration(value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid positive duration %q", value)
	}
	return d, nil
}

func duration(value string, fallback time.Duration) (time.Duration, error) {
	if value == "" {
		return fallback, nil
	}
	return parseDuration(value)
}

func validateStability(s Stability) error {
	q, _ := duration(s.Quiet, 100*time.Millisecond)
	limit, _ := duration(s.Timeout, 10*time.Second)
	if q > limit {
		return fmt.Errorf("quiet exceeds timeout")
	}
	return nil
}

func validateStep(s Step, app App) error {
	if s.Repeat != nil && s.Window != "" {
		return fmt.Errorf("window belongs on individual repeated steps")
	}
	input := s.input()
	if s.Measure != "" && input.Kind == "" {
		return fmt.Errorf("measure requires input")
	}
	if (len(s.Modifiers) > 0 || s.AfterInput != nil) && input.Kind == "" {
		return fmt.Errorf("modifiers and after_input require input")
	}
	if input.Kind != "" && input.Kind != "key" && input.Kind != "type" {
		if err := validatePoints(input.Points, app); err != nil {
			return err
		}
	}
	if (s.Button != "" || s.Count != 0) && s.Click == nil {
		return fmt.Errorf("button and count require click")
	}
	if s.Count > 2 {
		return fmt.Errorf("count must be 1 or 2")
	}
	if s.Wait != nil {
		return validateWait(*s.Wait, app)
	}
	if s.Shot != nil && !safeName.MatchString(s.Shot.Name) {
		return fmt.Errorf("invalid shot name %q", s.Shot.Name)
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

func validateWait(w Wait, app App) error {
	if w.Ready && app.Ready == nil {
		return fmt.Errorf("wait.ready requires app.signal")
	}
	if len(w.Masks) > 0 && w.Stable == "" && w.Screen == "" {
		return fmt.Errorf("masks require stable or screen")
	}
	if w.Stable != "" {
		return validateStability(Stability{Quiet: w.Stable, Timeout: w.Timeout})
	}
	return nil
}

func checkIdentifier(v reflect.Value) error {
	if !safeName.MatchString(v.String()) {
		return fmt.Errorf("invalid name %q", v.String())
	}
	return nil
}

func checkWorkFiles(v reflect.Value) error {
	for _, key := range v.MapKeys() {
		if !filepath.IsLocal(strings.TrimPrefix(key.String(), "{{work}}/")) {
			return fmt.Errorf("setup file must stay within work: %s", key.String())
		}
	}
	return nil
}

func checkSize(v reflect.Value) error {
	size := v.Interface().([]int)
	if len(size) != 2 || size[0] < 1 || size[1] < 1 || size[0] > maxSide || size[1] > maxSide || size[0]*size[1] > maxFramePixels {
		return fmt.Errorf("app.size requires dimensions in 1..8192 and at most 32000000 pixels")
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
func validateScenarioSteps(s Scenario, app App, settling Stability) error {
	measures := map[string]int{}
	shots := map[string]bool{}
	err := walkSteps(s.Steps, func(step Step, times int) error {
		if err := validateStep(step, app); err != nil {
			return err
		}
		if step.Shot != nil {
			if shots[step.Shot.Name] {
				return fmt.Errorf("duplicate shot %s", step.Shot.Name)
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
	if _, err := MetricNames(s); err != nil {
		return err
	}
	if s.Expect != nil && (s.Expect.RSSGrowth == nil || measures[s.Expect.RSSGrowth.After] < 2) {
		return fmt.Errorf("rss_growth requires an after measurement repeated at least twice")
	}
	return nil
}

// walkSteps visits every authored step once with the number of times it executes,
// enforcing repeat nesting and the expanded step limit.
func walkSteps(steps []Step, visit func(Step, int) error) error {
	total := 0
	var walk func([]Step, int, int) error
	walk = func(steps []Step, times, depth int) error {
		for _, step := range steps {
			if err := visit(step, times); err != nil {
				return err
			}
			r := step.Repeat
			if r == nil {
				total += times
				if total > maxExpanded {
					return fmt.Errorf("more than %d expanded steps", maxExpanded)
				}
				continue
			}
			if depth >= maxDepth || r.Count > maxRepeat || times > maxExpanded/r.Count {
				return fmt.Errorf("repeat requires 1..%d executions, depth <= %d and <= %d expanded steps", maxRepeat, maxDepth, maxExpanded)
			}
			if err := walk(r.Steps, times*r.Count, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(steps, 1, 0)
}

// expandedSteps lists the steps in execution order with every repeat unrolled.
func expandedSteps(steps []Step) []Step {
	var result []Step
	for _, step := range steps {
		if step.Repeat == nil {
			result = append(result, step)
			continue
		}
		for range step.Repeat.Count {
			result = append(result, expandedSteps(step.Repeat.Steps)...)
		}
	}
	return result
}

// followingWait returns the condition wait completing a measured input at index.
func followingWait(steps []Step, index int) *Wait {
	if index+1 < len(steps) {
		w := steps[index+1].Wait
		if w != nil && w.For == "" {
			return w
		}
	}
	return nil
}

func validateMeasurementWaits(steps []Step, settling Stability) error {
	steps = expandedSteps(steps)
	for i, step := range steps {
		if step.Measure != "" && followingWait(steps, i) != nil && (step.Window == "active") != (steps[i+1].Window == "active") {
			return fmt.Errorf("measured input and its completion wait must select the same window")
		}
		after := settling.AfterInput
		if step.AfterInput != nil {
			after = step.AfterInput
		}
		if step.Measure != "" && followingWait(steps, i) == nil && after != nil && !*after {
			return fmt.Errorf("measure requires a following condition wait or automatic settling")
		}
	}
	return nil
}
