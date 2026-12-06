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

func (s *Spec) validate() error {
	if s.Version != "1" {
		return fmt.Errorf("version must be '1'")
	}
	if len(s.Scenarios) == 0 {
		return fmt.Errorf("scenarios must not be empty")
	}
	if err := validateStability(s.Stable); err != nil {
		return err
	}
	if err := validateThreshold(s.Compare); err != nil {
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
		if len(scenario.Steps) == 0 {
			return fmt.Errorf("%s: empty steps", scenario.Name)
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
	if _, err := regexp.Compile(a.WindowTitle); err != nil {
		return fmt.Errorf("app.window_title: %w", err)
	}
	if _, err := duration(a.Timeout, 30*time.Second); err != nil {
		return err
	}
	if a.Command == "" {
		return fmt.Errorf("app.command is required")
	}
	if len(a.Size) != 2 || a.Size[0] < 1 || a.Size[1] < 1 || a.Size[0] > 8192 || a.Size[1] > 8192 || a.Size[0]*a.Size[1] > maxFramePixels {
		return fmt.Errorf("app.size requires dimensions in 1..8192 and at most 32000000 pixels")
	}
	if a.Ready != nil {
		if err := validateSignal(*a.Ready); err != nil {
			return err
		}
	}
	paths := make([]string, 0, len(a.Files)+len(a.CopyFiles))
	for path := range a.Files {
		paths = append(paths, path)
	}
	for path := range a.CopyFiles {
		paths = append(paths, path)
	}
	for _, path := range paths {
		p := strings.TrimPrefix(path, "{{work}}/")
		if !filepath.IsLocal(p) {
			return fmt.Errorf("setup file must stay within work: %s", path)
		}
	}
	return nil
}

func duration(value string, fallback time.Duration) (time.Duration, error) {
	if value == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid positive duration %q", value)
	}
	return d, nil
}

func validateStability(s Stability) error {
	if err := validateMasks(s.Masks); err != nil {
		return err
	}
	q, err := duration(s.Quiet, 100*time.Millisecond)
	if err != nil {
		return err
	}
	limit, err := duration(s.Timeout, 10*time.Second)
	if err != nil {
		return err
	}
	if q > limit {
		return fmt.Errorf("quiet exceeds timeout")
	}
	return nil
}
func validateSignal(s Signal) error {
	if s.File == "" {
		return fmt.Errorf("signal.file is required")
	}
	q, err := duration(s.Duration, 100*time.Millisecond)
	if err != nil {
		return err
	}
	limit, err := duration(s.Timeout, 60*time.Second)
	if err != nil {
		return err
	}
	if q > limit {
		return fmt.Errorf("ready duration exceeds timeout")
	}
	return nil
}
func validateThreshold(t Threshold) error {
	if t.Channel != nil && (*t.Channel < 0 || *t.Channel > 255) {
		return fmt.Errorf("channel must be in 0..255")
	}
	if t.Percent != nil && !(*t.Percent >= 0 && *t.Percent <= 100) {
		return fmt.Errorf("percent must be in 0..100")
	}
	return nil
}
func validateShot(s Shot) error {
	if !safeName.MatchString(s.Name) {
		return fmt.Errorf("invalid shot name %q", s.Name)
	}
	if err := validateMasks(s.Masks); err != nil {
		return err
	}
	return validateThreshold(s.Threshold)
}

func validateStep(s Step, app App) error {
	if err := validateChoice(reflect.ValueOf(s)); err != nil {
		return err
	}
	if s.Window != "" && s.Window != "subject" && s.Window != "active" {
		return fmt.Errorf("window must be subject or active")
	}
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
	if err := validatePoints(s, app); err != nil {
		return err
	}
	if s.Button != "" || s.Count != 0 {
		if s.Click == nil {
			return fmt.Errorf("button and count require click")
		}
		if s.Button != "" && s.Button != "left" && s.Button != "right" && s.Button != "middle" {
			return fmt.Errorf("button must be left, right or middle")
		}
		if s.Count != 0 && s.Count != 1 && s.Count != 2 {
			return fmt.Errorf("count must be 1 or 2")
		}
	}
	if s.Wait != nil {
		return validateWait(*s.Wait, app)
	}
	if s.Shot != nil {
		return validateShot(*s.Shot)
	}

	return nil
}

func validatePoints(s Step, app App) error {
	for _, item := range []struct {
		p []int
		n int
	}{{s.Click, 2}, {s.Move, 2}, {s.Drag, 4}, {s.Wheel, 3}} {
		if item.p == nil {
			continue
		}
		if len(item.p) != item.n {
			return fmt.Errorf("input needs %d coordinates", item.n)
		}
		n := item.n
		if n == 3 {
			n = 2
			if item.p[2] < -1000 || item.p[2] > 1000 {
				return fmt.Errorf("wheel notches exceed 1000")
			}
		}
		for i := 0; i < n; i++ {
			if item.p[i] < 0 || item.p[i] >= app.Size[i%2] {
				return fmt.Errorf("input coordinate outside client area")
			}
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
	if err := validateChoice(reflect.ValueOf(w)); err != nil {
		return err
	}
	for _, d := range []string{w.For, w.Stable, w.Timeout} {
		if _, err := duration(d, time.Second); err != nil {
			return err
		}
	}
	if w.Ready && app.Ready == nil {
		return fmt.Errorf("wait.ready requires app.signal")
	}
	if w.Screen != "" && !safeName.MatchString(w.Screen) {
		return fmt.Errorf("invalid screen name")
	}
	if len(w.Masks) > 0 && w.Stable == "" && w.Screen == "" {
		return fmt.Errorf("masks require stable or screen")
	}
	if err := validateMasks(w.Masks); err != nil {
		return err
	}
	if w.Stable != "" {
		return validateStability(Stability{Quiet: w.Stable, Timeout: w.Timeout})
	}
	return nil
}
