package spec

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
)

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
	if a.Cmd() == "" {
		return fmt.Errorf("app.command is required")
	}
	if a.Size == nil {
		return fmt.Errorf("app.size is required")
	}
	if !a.RunsInShell() {
		// With shell: true the shell expands a name kago does not define.
		if err := checkReferences("command", a.Cmd()); err != nil {
			return at(a.Command, err)
		}
	}
	if err := checkCommand(a.Cmd(), a.RunsInShell()); err != nil {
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

// overridesQuiet reports whether the step sets its own settling quiet interval.
func (s Step) overridesQuiet() bool { return !s.StableFor.IsZero() }

// checkEnvironment checks the guarded fields of one scenario: app.command
// unless it runs through the shell, app.cwd and every type step.
func (s *Spec) checkEnvironment(scenario Scenario) error {
	app := s.Resolve(scenario).App
	if err := checkEnvironment("app.command", app.Cmd(), app.RunsInShell()); err != nil {
		return err
	}
	if err := checkEnvironment("app.cwd", app.Dir(), false); err != nil {
		return err
	}
	return walkSteps(scenario.Steps, func(step *Step, _ int) error {
		if step.Type == nil {
			return nil
		}
		return checkEnvironment("type", *step.Type, false)
	})
}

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

// CheckDirectories rejects a scenario name defined by two spec files of one
// directory, for every directory that holds one of paths. The spec files of a
// directory share the approved images under __screens__/<platform>/<scenario>,
// so such scenarios would compare with, overwrite and prune each other's
// images. Every *.kago.yaml and *.kago.yml file of the directory counts,
// selected for the run or not; a file that is not YAML is left to its own run.
func CheckDirectories(paths []string) error {
	var dirs []string
	for _, path := range paths {
		if dir := filepath.Dir(path); !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	for _, dir := range dirs {
		var files []string
		for _, pattern := range []string{"*.kago.yaml", "*.kago.yml"} {
			matches, err := filepath.Glob(filepath.Join(dir, pattern))
			if err != nil {
				return err
			}
			files = append(files, matches...)
		}
		slices.Sort(files)
		defined := map[string]string{}
		for _, file := range files {
			for _, s := range scenarioNames(file) {
				if first, ok := defined[s.name]; ok {
					return diag.Spec.Errorf("%s:%d: scenario %s is also defined at %s; spec files in one directory share the approved images under __screens__/<platform>/<scenario>, so rename one of the scenarios", file, s.line, s.name, first)
				}
				defined[s.name] = fmt.Sprintf("%s:%d", file, s.line)
			}
		}
	}
	return nil
}

// namedScenario is a scenario name and the line that defines it.
type namedScenario struct {
	name string
	line int
}

// scenarioNames reads the scenario names of a spec file without validating
// it; a file that cannot be read or is not YAML yields none.
func scenarioNames(path string) []namedScenario {
	// #nosec G304 -- The path is a spec file beside one the caller selected.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	tree, err := parser.ParseBytes(data, 0)
	if err != nil || len(tree.Docs) != 1 {
		return nil
	}
	var names []namedScenario
	for _, scenario := range sequence(mappingValue(tree.Docs[0].Body, "scenarios")) {
		if name, ok := mappingValue(scenario, "name").(*ast.StringNode); ok {
			names = append(names, namedScenario{name.Value, name.GetToken().Position.Line})
		}
	}
	return names
}

// mappingValue returns the value of key in a mapping node, or nil.
func mappingValue(node ast.Node, key string) ast.Node {
	mapping, ok := node.(ast.MapNode)
	if !ok {
		return nil
	}
	for it := mapping.MapRange(); it.Next(); {
		if k, ok := it.Key().(*ast.StringNode); ok && k.Value == key {
			return it.Value()
		}
	}
	return nil
}

// sequence returns the values of a sequence node, or nil.
func sequence(node ast.Node) []ast.Node {
	if seq, ok := node.(*ast.SequenceNode); ok {
		return seq.Values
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
		// Metric names already start with the scenario name and a dot; a
		// label that repeats them is rejected, one that only shares leading
		// characters with the name, such as zoom-in in zoom, is not.
		prefix := strings.ToLower(scenario.Name)
		if step.Measure == prefix || strings.HasPrefix(step.Measure, prefix+".") {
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
