package spec

import (
	"fmt"
	"iter"
	"slices"

	"github.com/nao1215/kago/internal/gui"
)

// Step holds exactly one action plus optional input modifiers.
type Step struct {
	// Window selects subject or active for this step; omission always returns to the subject.
	Window gui.Window `json:"window,omitempty"`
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
	Button gui.Button `json:"button,omitempty"`
	// Times presses the button once or twice in one click sequence; 2 is a double click.
	Times int `json:"times,omitempty"`
	// Move moves the isolated pointer.
	Move []Coordinate `json:"move,omitempty"`
	// Drag holds the primary button between two points.
	Drag []Coordinate `json:"drag,omitempty"`
	// Wheel sends notches at a client point.
	Wheel []Coordinate `json:"wheel,omitempty"`
	// Mods holds modifier keys during a pointer action.
	Mods []gui.Modifier `json:"mods,omitempty"`
	// Wait selects one waiting contract.
	Wait *Wait `json:"wait,omitempty"`
	// Resize sets the subject's logical client width and height.
	Resize []int `json:"resize,omitempty"`
	// Remember names a capture for comparison in this execution.
	Remember *Remember `json:"remember,omitempty"`
	// SameAs compares with a previous remember or shot.
	SameAs string `json:"same_as,omitempty"`
	// Shot compares or approves a frame.
	Shot *Shot `json:"shot,omitempty"`
	// Exec runs a command on the host while the application keeps running.
	Exec *Exec `json:"exec,omitempty"`
	// Clipboard replaces what the clipboard holds.
	Clipboard *Clipboard `json:"clipboard,omitempty"`
	// Restart ends the application and starts it again in the same workdir.
	Restart *Restart `json:"restart,omitempty"`
	// Burst sends its inputs back to back, settling only after the last.
	Burst []Burst `json:"burst,omitempty"`
}

// Burst is one input of a burst: a step that holds only an input action and
// its button, times and mods.
type Burst Step

// Input is the driver input the step sends; its Kind is empty for a wait or shot.
func (s Step) Input() gui.Input {
	in := gui.Input{Modifiers: s.Mods, Button: s.Button, Count: s.Times}
	if i := slices.Index(s.Mods, gui.CmdOrCtrl); i >= 0 {
		in.Modifiers = slices.Clone(s.Mods)
		in.Modifiers[i] = gui.CmdOrCtrl.Resolve(thisHost.goos)
	}
	if s.Key != nil {
		in.Kind = gui.Key
		in.Text = *s.Key
	}
	if s.Type != nil {
		in.Kind = gui.Type
		in.Text = *s.Type
	}
	if key, points := s.pointerAction(); key != "" {
		in.Kind, in.Points = pointerKinds[key], ints(points)
	}
	return in
}

// Shot identifies a capture and optional comparison overrides.
type Shot struct {
	// AllowBlank permits a uniform capture or an entirely transparent approved image.
	AllowBlank bool `json:"allow_blank,omitempty"`
	// Name identifies the capture within the scenario.
	Name string `json:"name,omitempty"`
	// Masks contains ignored [x,y,width,height] rectangles.
	Masks Rectangles `json:"masks,omitempty"`
	// Threshold overrides suite comparison settings.
	Threshold Threshold `json:"threshold,omitempty"`
}

// Remember takes the same comparison settings as Shot without approving an image.
type Remember Shot

// CaptureSettings returns the settings of a shot or remember definition,
// or nil for a step that defines no capture.
func (s Step) CaptureSettings() *Shot {
	if s.Remember != nil {
		return (*Shot)(s.Remember)
	}
	return s.Shot
}

// Restart is a restart step: kago ends the application as it does when the
// scenario ends and starts it again in the same workdir.
type Restart struct{}

// walkSteps visits every authored step once with the number of times it
// executes, a burst's inputs after the burst, enforcing repeat nesting and
// the expanded step limit.
func walkSteps(steps []Step, visit func(*Step, int) error) error {
	total := 0
	var walk func([]Step, int, int) error
	walk = func(steps []Step, times, depth int) error {
		for i := range steps {
			step := &steps[i]
			if err := visit(step, times); err != nil {
				return err
			}
			// A burst's inputs are visited as steps of their own and count
			// toward the expanded steps, as the inputs they send.
			for j := range step.Burst {
				total += times
				if err := visit((*Step)(&step.Burst[j]), times); err != nil {
					return err
				}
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

// EachStep yields the authored steps in written order: a repeat's steps
// once, after the repeat, and a burst's inputs, as steps, after the burst.
// Code outside this package walks steps only through it, so a new step that
// holds others is walked everywhere at once.
func EachStep(steps []Step) iter.Seq[*Step] {
	return func(yield func(*Step) bool) { eachStep(steps, yield) }
}

// eachStep yields the steps as EachStep does and reports whether to go on.
func eachStep(steps []Step, yield func(*Step) bool) bool {
	for i := range steps {
		step := &steps[i]
		if !yield(step) {
			return false
		}
		for j := range step.Burst {
			if !yield((*Step)(&step.Burst[j])) {
				return false
			}
		}
		if step.Repeat != nil && !eachStep(step.Repeat.Steps, yield) {
			return false
		}
	}
	return true
}

// sizedSteps visits steps in execution order with the subject size in force.
// Call only after walkSteps has checked the expansion limit.
func sizedSteps(steps []Step, initial []int) iter.Seq2[*Step, []int] {
	return func(yield func(*Step, []int) bool) {
		size := initial
		for _, step := range expandedRefs(steps) {
			switch {
			case step.Resize != nil:
				size = step.Resize
			case step.Restart != nil:
				size = initial
			}
			if !yield(step, size) {
				return
			}
			for i := range step.Burst {
				if !yield((*Step)(&step.Burst[i]), size) {
					return
				}
			}
		}
	}
}

// validateCapture visits each definition once in written order. A repeat
// always runs at least once, so even its first pass must have a reference.
func validateCapture(step *Step, captures map[string]bool) error {
	if name := step.SameAs; name != "" {
		if _, ok := captures[name]; !ok {
			return fmt.Errorf("same_as %s requires an earlier remember or shot in this scenario", name)
		}
	}
	capture := step.CaptureSettings()
	if capture == nil {
		return nil
	}
	if shot, ok := captures[capture.Name]; ok {
		if shot && step.Shot != nil {
			return fmt.Errorf("duplicate shot %s", capture.Name)
		}
		return fmt.Errorf("duplicate shot or remember name %s", capture.Name)
	}
	captures[capture.Name] = step.Shot != nil
	return nil
}
