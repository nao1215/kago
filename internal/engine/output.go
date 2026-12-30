package engine

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/nao1215/kago/internal/fsutil"
	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/spec"
)

// waitOutput waits until the application's output since the scenario
// started matches the wait's pattern, reading it again whenever the
// application writes more.
func (e *execution) waitOutput(ctx context.Context, w spec.Wait) error {
	pattern, err := regexp.Compile(w.Output)
	if err != nil {
		return fmt.Errorf("wait.output: %w", err)
	}
	timeout := w.Timeout.Or(spec.OutputTimeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		text, changed := e.device.Output()
		if pattern.MatchString(text) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait.output %q: the application's output did not match within %s: %w (its output ends with %q)", w.Output, timeout, ctx.Err(), process.Tail(text, process.QuoteLimit))
		case <-changed:
		}
	}
}

// outputMark is where a step started in the application's output.
type outputMark struct {
	step   int
	millis float64
	offset int
}

// applicationLog is the name of the application's output in a scenario's
// artifacts directory.
const applicationLog = "application.log"

// writeApplicationLog writes what the application wrote to its standard
// output and error during the scenario, with a line where each step started
// and its time on the flight recording's clock, so a run's output can be read
// beside its trace whether the scenario passed or failed.
func (e *execution) writeApplicationLog() error {
	output, _ := e.device.Output()
	if output == "" {
		return nil
	}
	return fsutil.WriteBytes(e.evidence.path(applicationLog), []byte(markSteps(output, e.evidence.marks)))
}

// markSteps inserts a line before the output of each step. The output keeps
// only its last megabyte; when that dropped the start, the step lines would
// fall in the wrong place, so the output is returned as it is.
func markSteps(output string, marks []outputMark) string {
	for _, m := range marks {
		if m.offset > len(output) || len(output) >= process.LogLimit {
			return output
		}
	}
	var b strings.Builder
	at := 0
	for _, m := range marks {
		b.WriteString(output[at:m.offset])
		if m.offset > 0 && output[m.offset-1] != '\n' {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "--- kago: step %d at %.0fms ---\n", m.step, m.millis)
		at = m.offset
	}
	b.WriteString(output[at:])
	return b.String()
}

// clues describes what the application last said about itself, for a wait
// that timed out: the value of the app.idle file and the end of its output.
func (e *execution) clues() string {
	var b strings.Builder
	if e.idle != nil {
		if p, err := e.resolveProbe(*e.idle); err == nil {
			data, absent, err := e.work.readProbe(p.Path, probeLimit)
			if err == nil {
				fmt.Fprintf(&b, "; app.idle.file %s holds %s", p.Path, probeValue(data, absent))
			}
		}
	}
	if text, _ := e.device.Output(); text != "" {
		fmt.Fprintf(&b, "; the application's output ends with %q", process.Tail(text, process.QuoteLimit))
	}
	return b.String()
}
