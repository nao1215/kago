package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/diag"
)

var metricPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)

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

// MetricNames returns the complete namespace and rejects normalization collisions.
func MetricNames(scenario Scenario) ([]string, error) {
	names := []string{metricName(scenario.Name, "rss_end")}
	err := walkSteps(scenario.Steps, func(step Step, _ int) error {
		if step.Measure == "" {
			return nil
		}
		if strings.HasPrefix(step.Measure, strings.ToLower(scenario.Name)) {
			return fmt.Errorf("measure %q must not start with its scenario name %q", step.Measure, scenario.Name)
		}
		names = append(names, metricName(scenario.Name, step.Measure), metricName(scenario.Name, step.Measure)+".rss")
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

// metricName qualifies a scenario-local label with its scenario.
func metricName(scenario, label string) string { return strings.ToLower(scenario) + "." + label }

func (e *execution) measuredInput(ctx context.Context, s Step, trace *Trace, completion *Trace) error {
	before, err := e.device.Capture(ctx)
	if err != nil {
		return err
	}
	ready, err := e.measuredReady(completion)
	if err != nil {
		return err
	}
	if ready != nil {
		defer ready.close()
	}
	start, err := e.deliver(ctx, s, trace)
	if err != nil {
		return err
	}
	waitStart := time.Now()
	last, err := e.measurementEnd(ctx, before, start, completion, ready)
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
		return diag.Ensure(fmt.Errorf("measure %q: %w", metricName(e.scenario.Name, s.Measure), err), diag.Execution)
	}
	rss, err := e.device.Memory(ctx)
	if err != nil {
		return err
	}
	if e.samples == nil {
		e.samples = map[string]int{}
	}
	e.samples[s.Measure]++
	trace.Measurement = &Measurement{Sample: e.samples[s.Measure], Name: metricName(e.scenario.Name, s.Measure), Duration: last.Sub(start), RSS: rss}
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
			name := metricName(result.Name, "rss_end")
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
	for _, result := range results {
		for _, trace := range result.Steps {
			if m := trace.Measurement; m != nil && m.Duration <= 0 {
				return fmt.Errorf("invalid nonpositive duration for metric %q", m.Name)
			}
		}
	}
	metrics := measurements(results)
	if len(metrics) == 0 {
		return removeEmptyMetrics(path)
	}
	for _, m := range metrics {
		if !metricPattern.MatchString(m.Name) || reservedMetric(m.Name) || m.Value < 0 || math.IsNaN(m.Value) || math.IsInf(m.Value, 0) {
			return fmt.Errorf("invalid metric %q", m.Name)
		}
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
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".metrics-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.Write(append(data, '\n'))
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func checkGrowth(scenario Scenario, traces []Trace) error {
	if scenario.Expect == nil || scenario.Expect.RSSGrowth == nil {
		return nil
	}
	g := scenario.Expect.RSSGrowth
	name := metricName(scenario.Name, g.After)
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
		return assertion{message: fmt.Sprintf("rss_growth after %s: %d bytes exceeds %.6g times %d bytes", g.After, last, g.AtMost, first)}
	}
	return nil
}

func reservedMetric(name string) bool {
	switch name {
	case "latency", "throughput", "cpu_user", "cpu_system", "cpu_total", "cpu_utilization", "peak_rss":
		return true
	default:
		return false
	}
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

func (e *execution) measurementEnd(ctx context.Context, before *image.RGBA, start time.Time, completion *Trace, ready *readyWait) (time.Time, error) {
	stability := e.stability()
	if completion != nil {
		w := *completion.Step.Wait
		if ready != nil {
			completion.Reason = "ready"
			return ready.wait(ctx)
		}
		if w.Screen != "" {
			completion.Reason = "approved image"
			err := e.until(ctx, w, before)
			return time.Now(), err
		}
		completion.Reason = "stable"
		stability = Stability{Quiet: w.Stable, Timeout: w.Timeout, Masks: w.Masks}
	}
	quiet, _ := duration(stability.Quiet, 100*time.Millisecond)
	timeout, _ := duration(stability.Timeout, 10*time.Second)
	return settle(ctx, e.device.Changes(), e.device.Capture, stability.Masks, quiet, timeout, before, start)
}

func (e *execution) measuredReady(completion *Trace) (*readyWait, error) {
	if completion == nil || !completion.Step.Wait.Ready {
		return nil, nil
	}
	signal := e.signal(*e.app.Ready)
	if completion.Step.Wait.Timeout != "" {
		signal.Timeout = completion.Step.Wait.Timeout
	}
	return newReadyWait(signal, true)
}
