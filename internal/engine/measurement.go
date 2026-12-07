package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"slices"
	"time"

	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/spec"
)

// Measurement is one successful input's latency and process-tree RSS sample.
type Measurement struct {
	// Sample is the one-based occurrence of this metric within its scenario.
	Sample int `json:"sample"`
	// Name is the fully qualified metric name.
	Name string `json:"name"`
	// Duration ends at observed completion, excluding quiet and ready hold intervals.
	Duration time.Duration `json:"duration_ns"`
	// RSS is the sum of resident bytes over the launched process tree, not PSS.
	RSS uint64 `json:"rss_bytes"`
}

// Metric is a himorime version-one observation; durations are nanoseconds.
type Metric struct {
	// Name is unique within a metrics file.
	Name string `json:"name"`
	// Kind identifies the value's unit.
	Kind string `json:"kind"`
	// Value is finite and nonnegative.
	Value float64 `json:"value"`
}

func (e *execution) measuredInput(ctx context.Context, pair measuredPair, trace *Trace) error {
	s, completion := pair.input, pair.completion
	before, err := e.device.Capture(ctx)
	if err != nil {
		return err
	}
	file, err := e.measuredFile(pair)
	if err != nil {
		return err
	}
	if file != nil {
		defer file.close()
	}
	process.DebugMark("kago measure-before-deliver")
	start, err := e.deliver(ctx, s, trace)
	if err != nil {
		return err
	}
	process.DebugMark("kago measure-delivered start=%d", start.UnixNano())
	waitStart := time.Now()
	last, err := e.measurementEnd(ctx, pair, before, start, file)
	process.DebugMark("kago measure-end last=%d dur=%s err=%v", last.UnixNano(), last.Sub(start), err)
	trace.WaitDuration = time.Since(waitStart)
	trace.Reason = "measured stable after input"
	if completion != nil {
		completion.Duration = trace.WaitDuration
		completion.WaitDuration = trace.WaitDuration
		trace.Reason = "measured through following " + completion.Reason
	}
	if err == nil && !last.After(start) {
		err = fmt.Errorf("no visible change after input")
	}
	if err != nil {
		return executionError(fmt.Errorf("measure %q: %w", spec.MetricName(e.scenario.Name, s.Measure), err))
	}
	rss, err := e.device.Memory(ctx)
	if err != nil {
		return err
	}
	if e.samples == nil {
		e.samples = map[string]int{}
	}
	e.samples[s.Measure]++
	trace.Measurement = &Measurement{Sample: e.samples[s.Measure], Name: spec.MetricName(e.scenario.Name, s.Measure), Duration: last.Sub(start), RSS: rss}
	return nil
}

func median(values []float64) float64 {
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return sorted[n/2-1]/2 + sorted[n/2]/2
}

func measurements(results []Result) []Metric {
	values := map[string][]float64{}
	kinds := map[string]string{}
	for _, result := range results {
		for _, trace := range result.Steps {
			if m := trace.Measurement; m != nil {
				values[m.Name] = append(values[m.Name], float64(m.Duration))
				kinds[m.Name] = "duration"
				values[m.Name+".rss"] = append(values[m.Name+".rss"], float64(m.RSS))
				kinds[m.Name+".rss"] = "bytes"
			}
		}
		if result.RSSEnd != nil {
			name := spec.MetricName(result.Name, "rss_end")
			values[name] = []float64{float64(*result.RSSEnd)}
			kinds[name] = "bytes"
		}
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)
	metrics := make([]Metric, 0, len(names))
	for _, name := range names {
		metrics = append(metrics, Metric{Name: name, Kind: kinds[name], Value: median(values[name])})
	}
	return metrics
}

// WriteMetrics atomically writes median observations, or removes stale output if no samples exist.
func WriteMetrics(path string, results []Result) error {
	metrics := measurements(results)
	if len(metrics) == 0 {
		return removeEmptyMetrics(path)
	}
	data, err := json.MarshalIndent(struct {
		// Format identifies the himorime protocol version.
		Format string `json:"format"`
		// Metrics contains one observation per name.
		Metrics []Metric `json:"metrics"`
	}{"himorime-metrics/1", metrics}, "", "  ")
	if err != nil {
		return err
	}
	return writeBytes(path, append(data, '\n'))
}

func checkGrowth(scenario spec.Scenario, traces []Trace) error {
	if scenario.Assert == nil || scenario.Assert.RSSGrowth == nil {
		return nil
	}
	g := scenario.Assert.RSSGrowth
	name := spec.MetricName(scenario.Name, g.Measure)
	var samples []uint64
	for _, trace := range traces {
		if m := trace.Measurement; m != nil && m.Name == name {
			samples = append(samples, m.RSS)
		}
	}
	if len(samples) < 2 {
		return fmt.Errorf("rss_growth has fewer than two completed samples")
	}
	first, last := samples[0], samples[len(samples)-1]
	if float64(last) > float64(first)*g.AtMost {
		return assertion{message: fmt.Sprintf("rss_growth %s: %d bytes exceeds %.6g times %d bytes", g.Measure, last, g.AtMost, first)}
	}
	return nil
}

func removeEmptyMetrics(path string) error {
	// #nosec G703 -- The caller explicitly selects the output file.
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("metrics output is a directory")
	}
	// #nosec G703 -- Remove only the explicitly selected stale output file.
	return os.Remove(path)
}

// measurementEnd waits for the pair's completion, or for settling after the
// input without one, and returns when it was observed.
func (e *execution) measurementEnd(ctx context.Context, pair measuredPair, before *image.RGBA, start time.Time, file *fileWait) (time.Time, error) {
	stability := e.settling.Of(pair.input)
	if completion := pair.completion; completion != nil {
		w := *completion.Step.Wait
		c := w.Condition()
		completion.Reason = reason(c)
		switch c {
		case spec.ConditionFile:
			return file.wait(ctx)
		case spec.ConditionScreen:
			err := e.awaitScreen(ctx, w, before)
			return time.Now(), err
		default:
			stability = w.Settle()
		}
	}
	return settle(ctx, e.device.Changes(), e.device.Capture, stability.Masks, stability.Quiet, stability.Timeout, before, start)
}

// measuredFile starts watching the file of a following file wait before the
// measured input is delivered, so no write after the input is missed.
func (e *execution) measuredFile(pair measuredPair) (*fileWait, error) {
	if pair.completion == nil || pair.completion.Step.Wait.Condition() != spec.ConditionFile {
		return nil, nil
	}
	p, err := e.resolveProbe(pair.completion.Step.Wait.Probe())
	if err != nil {
		return nil, err
	}
	return newFileWait(p, true)
}
