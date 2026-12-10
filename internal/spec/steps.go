package spec

import "fmt"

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
