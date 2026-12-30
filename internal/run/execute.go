package run

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/nao1215/kago/internal/artifact"
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/engine"
	"github.com/nao1215/kago/internal/result"
)

// Options are what every scenario of a run is run with: the platform's
// approved images, whether to approve, what to keep and where. The engine
// defines them because it reads them for each scenario; the command line
// fills them through the run.
type Options = engine.Options

// Execute runs the jobs on parallel workers and calls finished with each
// result as its scenario ends, in completion order.
func Execute(ctx context.Context, jobs []Job, parallel int, factory driver.Factory, options engine.Options, p Policy, finished func(result.Result)) []result.Result {
	results := make([]result.Result, len(jobs))
	queue := make(chan int)
	var workers sync.WaitGroup
	for range min(parallel, len(jobs)) {
		workers.Go(func() {
			for i := range queue {
				j := jobs[i]
				results[i] = runScenario(ctx, j, factory, options, p)
				finished(results[i])
			}
		})
	}
	for i := range jobs {
		queue <- i
	}
	close(queue)
	workers.Wait()
	return results
}

// Policy is how often a scenario runs, as in atago: retries runs a failed
// scenario up to that many more times, and repeat runs every scenario that
// many times.
type Policy struct {
	// Retries is how many more times a failed scenario runs.
	Retries int
	// Repeat is how many times every scenario runs.
	Repeat int
	// StaleOnly retries only a failure that may be a stale frame, KGO1001.
	StaleOnly bool
}

// SetRetries accepts the numeric flag's original syntax or one selective retry.
func (p *Policy) SetRetries(value string) error {
	if value == "stale-frame" {
		p.Retries, p.StaleOnly = 1, true
		return nil
	}
	n, err := strconv.ParseInt(value, 0, strconv.IntSize)
	if err != nil {
		return fmt.Errorf("want a nonnegative retry count or stale-frame")
	}
	p.Retries, p.StaleOnly = int(n), false
	return nil
}

func (p Policy) again(r result.Result, attempt int) bool {
	if p.Repeat > 1 {
		return attempt < p.Repeat
	}
	return attempt <= p.Retries && r.Error != "" && (!p.StaleOnly || r.Code == diag.StaleFrame.String())
}

// runScenario runs j once, or again as p asks: with repeat every run, with
// retries until a run passes. The result is the last run's, with the count
// of runs and passes; a scenario that both failed and passed is flaky. The
// trace directory of each earlier run moves to <scenario>.attempt-N in the
// artifacts directory, so the failure a later run recovered from keeps its
// evidence.
func runScenario(ctx context.Context, j Job, factory driver.Factory, options engine.Options, p Policy) result.Result {
	var folded result.Result
	var total, passes int
	var earlier []string
	var codes map[int]string
	var duration time.Duration
	for {
		r := engine.Run(ctx, j.Suite, j.Scenario, factory, options)
		total++
		duration += r.Duration
		if r.Error == "" {
			passes++
		}
		if ctx.Err() != nil || !p.again(r, total) {
			folded = r
			break
		}
		dir, err := keepRun(options.Artifacts, j.Scenario.Name, total)
		if err != nil {
			r.Error = fmt.Sprintf("%s\nkeep run %d: %v", r.Error, total, err)
			r.Output = true
			folded = r
			break
		}
		if r.Code != "" {
			if codes == nil {
				codes = make(map[int]string)
			}
			codes[total] = r.Code
		}
		if dir != "" {
			earlier = append(earlier, dir)
		}
	}
	if total > 1 {
		folded.Attempts, folded.Passes, folded.EarlierRuns, folded.Duration = total, passes, earlier, duration
		folded.EarlierCodes = codes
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
	name := artifact.Attempt(scenario, n)
	to := filepath.Join(artifacts, name)
	if err := os.RemoveAll(to); err != nil {
		return "", err
	}
	return name, os.Rename(from, to)
}
