package spec

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/nao1215/kago/internal/driver"
)

// validate checks rules relating two or more fields; single values were checked by their kind while decoding.
func (s *Spec) validate() error {
	if err := validateSettling(s.Settling); err != nil {
		return at(&s.Settling, err)
	}
	if err := checkRemovals(s.App); err != nil {
		return at(&s.App, err)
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
		if err := validateApp(r.App, s.varSet()); err != nil {
			return fmt.Errorf("%s: %w", scenario.Name, at(app, err))
		}
		if err := checkHold("settling", r.Settling.Quiet, r.Settling.Timeout); err != nil {
			return fmt.Errorf("%s: %w", scenario.Name, at(settling, err))
		}
		if err := validateScenarioSteps(*scenario, r.App, r.Settling); err != nil {
			return fmt.Errorf("%s: %w", scenario.Name, at(scenario, err))
		}
	}
	return s.checkVarReferences()
}

// checkRemovals rejects idle: false and quit: false in the suite's app,
// which has no suite value to remove.
func checkRemovals(a App) error {
	if a.Idle != nil && a.Idle.off || a.Quit != nil && a.Quit.off {
		return fmt.Errorf("idle: false and quit: false remove the suite's value and belong in a scenario's app")
	}
	return nil
}

func validateApp(a App, vars map[string]bool) error {
	if a.Cmd() == "" {
		return fmt.Errorf("app.command is required")
	}
	if a.Size == nil {
		return fmt.Errorf("app.size is required: the window's content in logical pixels, such as size: [1280, 800]")
	}
	if !a.RunsInShell() {
		// With shell: true the shell expands a name kago does not define.
		if err := checkReferences("command", a.Cmd(), vars); err != nil {
			return at(a.Command, err)
		}
	}
	if err := checkCommand(a.Cmd(), a.RunsInShell()); err != nil {
		return err
	}
	if a.Idle != nil {
		p := a.Idle.Probe()
		if err := checkHold("app.idle", p.Hold, p.Timeout); err != nil {
			return at(a.Idle, err)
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
	if s.Record != nil && input.Kind == "" {
		return fmt.Errorf("record requires input")
	}
	if s.AfterInput != nil && input.Kind == "" {
		return fmt.Errorf("after_input requires input")
	}
	if s.overridesQuiet() && input.Kind == "" {
		return fmt.Errorf("stable_for on a step requires input")
	}
	if err := validateSettlingOverride(s, settling); err != nil {
		return err
	}
	if len(s.Mods) > 0 && !input.Kind.Pointer() {
		return fmt.Errorf("mods require click, move, drag or wheel; hold modifiers of a key in its chord, as in key: ctrl-a")
	}
	// An active window has its own size, which the driver checks when the
	// step selected it; app.size binds the subject only.
	if key, points := s.pointerAction(); key != "" && s.Window != driver.Active {
		if err := validatePoints(points, app.Size); err != nil {
			return err
		}
	}
	if (s.Button != "" || s.Times != 0) && s.Click == nil {
		return fmt.Errorf("button and times require click")
	}
	if s.Wait != nil {
		return at(s.Wait, validateWait("wait", *s.Wait, settling))
	}
	if s.Exec != nil {
		return checkCommand(s.Exec.Command, s.Exec.Shell)
	}
	return nil
}

// validateSettlingOverride checks the step's stable_for and record against
// the automatic settling after its input: a step's stable_for sets that
// settling's quiet interval, record: NAME measures through it, and
// record.until replaces it.
func validateSettlingOverride(s Step, settling Settle) error {
	if s.Record != nil && s.Record.Until != nil {
		if s.overridesQuiet() || s.AfterInput != nil {
			return fmt.Errorf("record.until replaces the settling after this input; remove the step's stable_for and after_input")
		}
		return at(s.Record.Until, validateWait("record.until", Wait(*s.Record.Until), settling))
	}
	if s.overridesQuiet() && !settling.After(s) {
		return fmt.Errorf("stable_for on a step sets the quiet interval of its automatic settling, which after_input: false turns off")
	}
	if s.Record != nil && !settling.After(s) {
		return fmt.Errorf("record: %s measures through the input's automatic settling, which after_input: false turns off; add until", s.Record.Name)
	}
	if settling.Of(s).Quiet > settling.Timeout {
		return fmt.Errorf("stable_for on a step exceeds settling.timeout")
	}
	return nil
}

// validatePoints keeps every known input position inside the client area of
// size; a wheel's third value counts notches.
func validatePoints(points []Coordinate, size []int) error {
	n := len(points)
	if n == 3 {
		n = 2
	}
	for i := range n {
		if points[i].known() && points[i].Value >= size[i%2] {
			return fmt.Errorf("input coordinate outside client area")
		}
	}
	return nil
}

func validateWait(scope string, w Wait, settling Settle) error {
	c := w.Condition()
	if w.Equals != nil && c != ConditionFile {
		return fmt.Errorf("%s.equals requires %s.file", scope, scope)
	}
	if len(w.Masks) > 0 && c != ConditionPixels {
		if c == ConditionScreen {
			return fmt.Errorf("%s.screen %s compares with the masks of shot %s; write the masks there", scope, w.Screen, w.Screen)
		}
		return fmt.Errorf("%s.masks require %s.pixels", scope, scope)
	}
	switch c {
	case ConditionDelay:
		if !w.Timeout.IsZero() || !w.StableFor.IsZero() {
			return fmt.Errorf("%s.delay takes no timeout or stable_for; a fixed wait cannot time out or hold", scope)
		}
	case ConditionFile:
		p := w.Probe()
		return checkHold(scope, p.Hold, p.Timeout)
	case ConditionScreen:
		return checkHold(scope, w.Hold(), w.ScreenDeadline())
	case ConditionOutput:
		if !w.StableFor.IsZero() {
			return fmt.Errorf("%s.output takes no stable_for; output that appeared stays written", scope)
		}
	case ConditionPixels:
		r := w.Settle(settling)
		return checkHold(scope, r.Quiet, r.Timeout)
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

// validateScenarioSteps checks rules spanning steps: repeat bounds, unique
// shots, screen waits naming a shot, record namespaces and rss_growth.
func validateScenarioSteps(s Scenario, app App, settling Settle) error {
	records := map[string]int{}
	shots := map[string]bool{}
	var screens []*Step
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
		if step.ScreenWait() != nil {
			screens = append(screens, step)
		}
		if step.Record != nil {
			records[strings.ToLower(step.Record.Name)] += times
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, step := range screens {
		if name := step.ScreenWait().Screen; !shots[name] {
			return at(step, fmt.Errorf("wait.screen %s names no shot of this scenario; a screen wait compares with the approved image, masks and threshold of the shot of that name", name))
		}
	}
	if _, err := MetricNames(s); err != nil {
		return err
	}
	return validateGrowth(s.Assert, records)
}

// validateGrowth requires rss_growth to name, by name only, a record that runs at least twice.
func validateGrowth(a *Assert, records map[string]int) error {
	if a == nil {
		return nil
	}
	g := a.RSSGrowth
	if g.Record.Until != nil {
		return at(a, fmt.Errorf("rss_growth.record names a record; until belongs on the recorded input"))
	}
	if records[strings.ToLower(g.Record.Name)] < 2 {
		return at(a, fmt.Errorf("rss_growth.record must name a record that runs at least twice"))
	}
	return nil
}

// ScreenWait returns the screen condition the step waits on, in a wait or
// in its record's until, or nil.
func (s Step) ScreenWait() *Wait {
	for _, w := range []*Wait{s.Wait, s.until()} {
		if w != nil && w.Condition() == ConditionScreen {
			return w
		}
	}
	return nil
}

// until is the condition ending the step's record, or nil.
func (s Step) until() *Wait {
	if s.Record == nil {
		return nil
	}
	return (*Wait)(s.Record.Until)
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

// Condition names the one condition a wait selects.
type Condition string

// The conditions of a wait.
const (
	// ConditionDelay holds for a fixed duration.
	ConditionDelay Condition = "delay"
	// ConditionPixels waits for unmasked pixels to stay unchanged.
	ConditionPixels Condition = "pixels"
	// ConditionScreen waits for an approved image.
	ConditionScreen Condition = "screen"
	// ConditionFile waits for a workdir file to hold.
	ConditionFile Condition = "file"
	// ConditionOutput waits for the application's output to match.
	ConditionOutput Condition = "output"
)

// OutputTimeout bounds an output wait without a timeout, as a file wait's
// default does.
const OutputTimeout = 5 * time.Second

// Condition returns the condition the wait selects; decoding guarantees exactly one.
func (w Wait) Condition() Condition {
	switch {
	case w.File != "":
		return ConditionFile
	case w.Output != "":
		return ConditionOutput
	case w.Screen != "":
		return ConditionScreen
	case !w.Delay.IsZero():
		return ConditionDelay
	default:
		return ConditionPixels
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

// overridesQuiet reports whether the step sets its own settling quiet interval.
func (s Step) overridesQuiet() bool { return !s.StableFor.IsZero() }

// CheckEnvironment checks the ${env:NAME} references of the guarded fields
// of one scenario: app.command, whether or not it runs through the shell,
// app.cwd and every type step. It reads the environment, so a run checks it
// once before its first scenario.
func (s *Spec) CheckEnvironment(scenario Scenario) error {
	app := s.Resolve(scenario).App
	if err := requireEnvironment("app.command", app.Cmd()); err != nil {
		return err
	}
	if err := requireEnvironment("app.cwd", app.Dir()); err != nil {
		return err
	}
	return walkSteps(scenario.Steps, func(step *Step, _ int) error {
		if step.Type == nil {
			return nil
		}
		return requireEnvironment("type", *step.Type)
	})
}

// ScenarioName is a scenario name and the line that defines it.
type ScenarioName struct {
	// Name is the scenario's name.
	Name string
	// Line is the line of the name in the spec file.
	Line int
}

// ScenarioNames reads the scenario names of the source of a spec file
// without validating it; a source that is not YAML yields none. A name is
// decoded by the rules a spec's string values follow, so every name the
// spec decoder accepts is found, block scalars included.
func ScenarioNames(data []byte) []ScenarioName {
	tree, err := parser.ParseBytes(data, 0)
	if err != nil || len(tree.Docs) != 1 {
		return nil
	}
	var names []ScenarioName
	for _, scenario := range sequence(mappingValue(tree.Docs[0].Body, "scenarios")) {
		node := mappingValue(scenario, "name")
		var name string
		if node != nil && decodeScalar(node, reflect.ValueOf(&name).Elem()) == nil {
			names = append(names, ScenarioName{name, node.GetToken().Position.Line})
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

// MetricNames returns the metric names a scenario reports and rejects
// normalization collisions among them.
func MetricNames(scenario Scenario) ([]string, error) {
	names := []string{MetricName(scenario.Name, "rss_end")}
	err := walkSteps(scenario.Steps, func(step *Step, _ int) error {
		if step.Record == nil {
			return nil
		}
		// Metric names already start with the scenario name and a dot; a
		// label that repeats them is rejected, one that only shares leading
		// characters with the name, such as zoom-in in zoom, is not.
		prefix, label := strings.ToLower(scenario.Name), strings.ToLower(step.Record.Name)
		if label == prefix || strings.HasPrefix(label, prefix+".") {
			return at(step, fmt.Errorf("record %q must not start with its scenario name %q", step.Record.Name, scenario.Name))
		}
		names = append(names, MetricName(scenario.Name, label), MetricName(scenario.Name, label)+".rss")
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

// MetricName qualifies a scenario-local label with its scenario, both read in lowercase.
func MetricName(scenario, label string) string {
	return strings.ToLower(scenario) + "." + strings.ToLower(label)
}
