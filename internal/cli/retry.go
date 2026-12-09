package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/engine"
)

// policy is how often a scenario runs, as in atago: retries runs a failed
// scenario up to that many more times, and repeat runs every scenario that
// many times.
type policy struct {
	retries int
	repeat  int
}

// runs returns how many times a scenario runs at most.
func (p policy) runs() int {
	if p.repeat > 1 {
		return p.repeat
	}
	return 1 + p.retries
}

// runScenario runs j once, or again as p asks: with repeat every run, with
// retries until a run passes. The result is the last run's, with the count
// of runs and passes; a scenario that both failed and passed is flaky. The
// trace directory of each earlier run moves to <scenario>.attempt-N in the
// artifacts directory, so the failure a later run recovered from keeps its
// evidence.
func runScenario(ctx context.Context, j job, factory driver.Factory, options engine.Options, p policy) engine.Result {
	var folded engine.Result
	var total, passes int
	var earlier []string
	var duration time.Duration
	for {
		r := engine.Run(ctx, j.suite, j.scenario, factory, options)
		total++
		duration += r.Duration
		if r.Error == "" {
			passes++
		}
		again := total < p.runs() && ctx.Err() == nil && (p.repeat > 1 || r.Error != "")
		if !again {
			folded = r
			break
		}
		dir, err := keepRun(options.Artifacts, j.scenario.Name, total)
		if err != nil {
			r.Error = fmt.Sprintf("%s\nkeep run %d: %v", r.Error, total, err)
			r.Output = true
			folded = r
			break
		}
		if dir != "" {
			earlier = append(earlier, dir)
		}
	}
	if total > 1 {
		folded.Attempts, folded.Passes, folded.EarlierRuns, folded.Duration = total, passes, earlier, duration
		folded.Flaky = passes > 0 && passes < total
	}
	return folded
}

// keepRun moves the trace directory of a scenario's run n to
// <scenario>.attempt-n and returns that name; "" when the run wrote none.
func keepRun(artifacts, scenario string, n int) (string, error) {
	from := filepath.Join(artifacts, scenario)
	if _, err := os.Stat(from); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	name := fmt.Sprintf("%s.attempt-%d", scenario, n)
	to := filepath.Join(artifacts, name)
	if err := os.RemoveAll(to); err != nil {
		return "", err
	}
	return name, os.Rename(from, to)
}
