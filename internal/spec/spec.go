// Package spec parses, validates and formats kago specs and holds their vocabulary.
package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"reflect"
	"regexp"
	"syscall"
	"time"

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
	// Vars defines integers by name for coordinates, per display or for all.
	Vars map[string]Var
	// VarsFrom is a file of more vars, relative to the spec directory unless absolute.
	VarsFrom string
	shared   map[string]Var // the vars of VarsFrom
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
	// WindowTitle filters initial and replacement subjects by a Go regular
	// expression; nil leaves it to the suite and an empty value accepts any title.
	WindowTitle *string
	// Timeout bounds each driver startup, window, input and capture operation.
	Timeout Duration
	// Command is tokenized and executed directly, as atago's run.command,
	// unless Shell is set; nil leaves it to the suite.
	Command *string
	// Shell runs Command through /bin/sh -c when true; nil leaves it to the suite.
	Shell *bool
	// Env overrides environment entries.
	Env map[string]string
	// Cwd is relative to the scenario workdir unless absolute; nil leaves it to
	// the suite and an empty value is the scenario workdir.
	Cwd *string
	// Size is the logical client width and height.
	Size []int
	// Idle is an optional probe on a file the application writes while it
	// is idle; it gates the first step, every input and every shot.
	Idle *Idle
	// Quit asks the application to exit cleanly when the scenario ends.
	Quit *Quit
	// Fixtures are written into the scenario workdir before launch.
	Fixtures []Fixture
}

// Idle is a probe on a file: idle once the file is a non-empty regular file,
// or holds Equals when written, for StableFor without interruption.
type Idle struct {
	// File is relative to the scenario workdir.
	File string
	// Equals is compared with CRLF read as LF and one trailing newline
	// ignored on both sides; nil when omitted, and a written empty value
	// requires an empty file.
	Equals *string
	// StableFor is how long the file must stay ready without interruption.
	StableFor Duration
	// Timeout bounds the wait.
	Timeout Duration
	// off marks a scenario's idle: false, which drops the suite's probe.
	off bool
}

// Quit is a clean exit protocol: kago creates File and waits up to Timeout
// for the application to exit.
type Quit struct {
	// File is relative to the scenario workdir.
	File string
	// Timeout bounds the wait for the exit.
	Timeout Duration
	// off marks a scenario's quit: false, which drops the suite's protocol.
	off bool
}

// Off reports a scenario's idle: false.
func (i Idle) Off() bool { return i.off }

// Off reports a scenario's quit: false.
func (q Quit) Off() bool { return q.off }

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
	Masks Rectangles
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
	// Record names the repeated record whose memory samples are compared; it
	// carries a name only.
	Record *Record
	// Lte is the largest last-to-first RSS ratio accepted.
	Lte float64
}

// Record names the latency and resident-memory sample of one input and the
// condition that completes it.
type Record struct {
	// Name is the scenario-local metric label.
	Name string `json:"name"`
	// Until is the condition that ends the measurement; nil measures through
	// the input's automatic settling.
	Until *Until `json:"until,omitempty"`
}

// Until is a wait condition other than delay that ends a record.
type Until Wait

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
	// Record measures this input's latency and resident memory.
	Record *Record `json:"record,omitempty"`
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
	Click []Coordinate `json:"click,omitempty"`
	// Button selects left, right or middle for click.
	Button driver.Button `json:"button,omitempty"`
	// Times presses the button once or twice in one click sequence; 2 is a double click.
	Times int `json:"times,omitempty"`
	// Move moves the isolated pointer.
	Move []Coordinate `json:"move,omitempty"`
	// Drag holds the primary button between two points.
	Drag []Coordinate `json:"drag,omitempty"`
	// Wheel sends notches at a client point.
	Wheel []Coordinate `json:"wheel,omitempty"`
	// Mods holds modifier keys during a pointer action.
	Mods []driver.Modifier `json:"mods,omitempty"`
	// Wait selects one waiting contract.
	Wait *Wait `json:"wait,omitempty"`
	// Shot compares or approves a frame.
	Shot *Shot `json:"shot,omitempty"`
	// Exec runs a command on the host while the application keeps running.
	Exec *Exec `json:"exec,omitempty"`
	// Restart ends the application and starts it again in the same workdir.
	Restart *Restart `json:"restart,omitempty"`
	// Burst sends its inputs back to back, settling only after the last.
	Burst []Burst `json:"burst,omitempty"`
}

// Burst is one input of a burst: a step that holds only an input action and
// its button, times and mods.
type Burst Step

// Wait selects one condition and optional bounds.
type Wait struct {
	// Delay holds for an explicit positive duration.
	Delay Duration `json:"delay,omitzero"`
	// Pixels selects visual stability; its only value is unchanged.
	Pixels Pixels `json:"pixels,omitempty"`
	// StableFor is how long the selected condition must hold without interruption.
	StableFor Duration `json:"stable_for,omitzero"`
	// Screen selects an approved checkpoint to wait for.
	Screen string `json:"screen,omitempty"`
	// File waits until a workdir file is a non-empty regular file, or equals Equals when written.
	File string `json:"file,omitempty"`
	// Equals is the text File must hold; nil when omitted, and a written
	// empty value requires an empty file.
	Equals *string `json:"equals,omitempty"`
	// Timeout bounds the selected condition.
	Timeout Duration `json:"timeout,omitzero"`
	// Masks excludes client rectangles from a pixels wait.
	Masks Rectangles `json:"masks,omitempty"`
	// Output is a Go regular expression the application's output must match.
	Output string `json:"output,omitempty"`
}

// Pixels names the visual condition of a wait.
type Pixels string

// Unchanged waits until the unmasked pixels stay unchanged for stable_for.
const Unchanged Pixels = "unchanged"

// pixelConditions lists the values of pixels.
var pixelConditions = []Pixels{Unchanged}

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
		return nil, decoder{}, diag.Syntax.Errorf("%w", sourceError(path, err))
	}
	if len(tree.Docs) != 1 || tree.Docs[0].Body == nil {
		return nil, decoder{}, diag.Syntax.Errorf("%s:1: exactly one YAML document is required", path)
	}
	lines := decoder{lines: map[uintptr]int{}}
	shared, err := lines.predefine(path, tree.Docs[0].Body)
	if err == nil {
		err = lines.node(tree.Docs[0].Body, reflect.ValueOf(&spec).Elem())
	}
	if err != nil {
		return nil, decoder{}, diag.Spec.Errorf("%s:%w", path, err)
	}
	spec.Path, spec.shared = path, shared
	if err := spec.validate(); err != nil {
		return nil, decoder{}, diag.Spec.Errorf("%s:%d: %w", path, lines.line(err), err)
	}
	return &spec, lines, nil
}

// Load reads and parses one spec and checks that every fixture source beside it can be read.
func Load(path string) (*Spec, error) {
	spec, _, err := LoadLines(path, "")
	return spec, err
}

// LoadLines is Load that also returns the source line of each scenario, by
// index, so a report can point at the scenario in the file. A display other
// than "" gives every coordinate expression its value on that display.
func LoadLines(path string, display driver.Display) (*Spec, []int, error) {
	data, err := readSpec(path)
	if err != nil {
		return nil, nil, err
	}
	spec, lines, err := parse(path, data)
	if err != nil {
		return nil, nil, err
	}
	err = spec.checkSources()
	if err == nil && display != "" {
		err = spec.evaluate(display)
	}
	if err != nil {
		return nil, nil, diag.Spec.Errorf("%s:%d: %w", path, lines.line(err), err)
	}
	located := make([]int, len(spec.Scenarios))
	for i := range spec.Scenarios {
		located[i] = lines.lines[reflect.ValueOf(&spec.Scenarios[i]).Pointer()]
	}
	return spec, located, nil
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
	file, err := openRegular(path)
	var failed *fs.PathError
	if errors.As(err, &failed) {
		return failed.Err
	}
	if err != nil {
		return err
	}
	return file.Close()
}

// readSpec reads the spec file at path, which must be a regular file.
func readSpec(path string) (data []byte, err error) {
	file, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	return io.ReadAll(file)
}

// openRegular opens the regular file at path for reading. The open does not
// block: a FIFO with no writer, which a blocking open waits on for good, is
// opened, found not to be a regular file and closed.
func openRegular(path string) (*os.File, error) {
	// #nosec G304 -- The path is a selected spec or a fixture source beside it.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = &fs.PathError{Op: "open", Path: path, Err: errors.New("is not a regular file")}
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// Duration is a positive Go duration as written in a spec; the zero value means omitted.
type Duration struct {
	text  string
	value time.Duration
}

var durationType = reflect.TypeFor[Duration]()

// parseDuration accepts a positive Go duration and keeps its spelling.
func parseDuration(text string) (Duration, error) {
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
	parsed, err := parseDuration(text)
	if err != nil {
		return err
	}
	*d = parsed
	return nil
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
	if key, points := s.pointerAction(); key != "" {
		in.Kind, in.Points = pointerKinds[key], ints(points)
	}
	return in
}

// RunsInShell reports whether the command runs through the shell.
func (a App) RunsInShell() bool { return a.Shell != nil && *a.Shell }

// Title is the window title filter; empty accepts any title.
func (a App) Title() string { return text(a.WindowTitle) }

// Cmd is the command as written; empty when no key set it.
func (a App) Cmd() string { return text(a.Command) }

// Dir is the working directory as written; empty is the scenario workdir.
func (a App) Dir() string { return text(a.Cwd) }

// text is the written value of an optional string, or empty when omitted.
func text(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
