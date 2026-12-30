package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"slices"
	"time"

	"github.com/nao1215/kago/internal/fsutil"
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

// recordedInput delivers a recorded input and measures it until its record
// completes: at the until condition, or through automatic settling without
// one. Completion must be observed after the input.
func (e *execution) recordedInput(ctx context.Context, s spec.Step, trace *Trace) (err error) {
	before, err := e.device.Capture(ctx)
	if err != nil {
		return err
	}
	file, err := e.recordFile(s.Record.Until)
	if err != nil {
		return err
	}
	if file != nil {
		defer func() { err = errors.Join(err, file.close()) }()
	}
	start, err := e.deliver(ctx, s, trace)
	if err != nil {
		return err
	}
	waitStart := time.Now()
	last, err := e.recordEnd(ctx, s, before, start, file)
	trace.WaitDuration = time.Since(waitStart)
	trace.Reason = "recorded through settling after input"
	if until := s.Record.Until; until != nil {
		trace.Reason = "recorded until " + reason(spec.Wait(*until).Condition())
	}
	name := spec.MetricName(e.scenario.Name, s.Record.Name)
	if err == nil && !last.After(start) {
		err = fmt.Errorf("no visible change after input")
	}
	if err != nil {
		return executionError(fmt.Errorf("record %q: %w", name, err))
	}
	rss, err := e.device.Memory(ctx)
	if err != nil {
		return err
	}
	if e.samples == nil {
		e.samples = map[string]int{}
	}
	e.samples[name]++
	trace.Measurement = &Measurement{Sample: e.samples[name], Name: name, Duration: last.Sub(start), RSS: rss}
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

// metricsFormat identifies the himorime protocol version of the metrics file.
const metricsFormat = "himorime-metrics/1"

// WriteMetrics atomically writes median observations, or removes stale output
// if no samples exist. An existing output is replaced or removed only when it
// is empty or holds earlier metrics.
func WriteMetrics(path string, results []Result) error {
	exists, err := checkMetricsOutput(path)
	if err != nil {
		return err
	}
	metrics := measurements(results)
	if len(metrics) == 0 {
		if !exists {
			return nil
		}
		// #nosec G703 -- Remove only the explicitly selected stale metrics file.
		return os.Remove(path)
	}
	data, err := json.MarshalIndent(struct {
		// Format identifies the himorime protocol version.
		Format string `json:"format"`
		// Metrics contains one observation per name.
		Metrics []Metric `json:"metrics"`
	}{metricsFormat, metrics}, "", "  ")
	if err != nil {
		return err
	}
	return writeBytes(path, append(data, '\n'))
}

// CheckMetrics rejects a metrics output WriteMetrics would refuse, so a run
// can fail before its scenarios instead of after them.
func CheckMetrics(path string) error {
	_, err := checkMetricsOutput(path)
	return err
}

// maxMetricsOutput bounds how much of an existing output is read to recognize it.
const maxMetricsOutput = 16 << 20

// checkMetricsOutput reports whether the metrics output exists. It refuses
// a directory, and a file that is neither empty nor earlier metrics, so a
// path given by mistake, such as a spec, is never replaced or removed.
func checkMetricsOutput(path string) (bool, error) {
	// #nosec G703 -- The caller explicitly selects the output file.
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.IsDir() {
		return false, fmt.Errorf("metrics output is a directory")
	}
	file, err := fsutil.OpenRegular(nil, path)
	if err != nil {
		return false, err
	}
	data, err := io.ReadAll(io.LimitReader(file, maxMetricsOutput+1))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return false, err
	}
	if len(data) == 0 {
		return true, nil
	}
	var earlier struct {
		// Format is the protocol version an earlier run wrote.
		Format string `json:"format"`
	}
	if len(data) > maxMetricsOutput || json.Unmarshal(data, &earlier) != nil || earlier.Format != metricsFormat {
		return false, fmt.Errorf("metrics output %s is not a %s file; choose another path or remove it", path, metricsFormat)
	}
	return true, nil
}

func checkGrowth(scenario spec.Scenario, traces []Trace) error {
	if scenario.Assert == nil || scenario.Assert.RSSGrowth == nil {
		return nil
	}
	g := scenario.Assert.RSSGrowth
	name := spec.MetricName(scenario.Name, g.Record.Name)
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
	if float64(last) > float64(first)*g.Lte {
		return assertion{message: fmt.Sprintf("rss_growth %s: %d bytes exceeds %.6g times %d bytes", g.Record.Name, last, g.Lte, first)}
	}
	return nil
}

// recordEnd waits for the record's until condition, or for settling after
// the input without one, and returns when completion was observed.
func (e *execution) recordEnd(ctx context.Context, s spec.Step, before *image.RGBA, start time.Time, file *fileWait) (time.Time, error) {
	stability := e.settling.Of(s)
	if s.Record.Until != nil {
		until := spec.Wait(*s.Record.Until)
		switch until.Condition() {
		case spec.ConditionFile:
			return file.wait(ctx)
		case spec.ConditionScreen:
			rule, ok := e.approvalSettle(until)
			if !ok {
				return e.awaitScreen(ctx, until, before)
			}
			stability = rule
		default:
			stability = until.Settle(e.settling)
		}
	}
	return settle(ctx, e.device.Changes(), e.device.Capture, e.device.FrameChanges, e.scale.Rectangles(stability.Masks), stability.Quiet, stability.Timeout, before, start)
}

// recordFile starts watching the file of a file until before the recorded
// input is delivered, so no write after the input is missed.
func (e *execution) recordFile(until *spec.Until) (*fileWait, error) {
	if until == nil || spec.Wait(*until).Condition() != spec.ConditionFile {
		return nil, nil
	}
	p := spec.Wait(*until).Probe()
	p.Scope = "record.until"
	p, err := e.resolveProbe(p)
	if err != nil {
		return nil, err
	}
	return newFileWait(e.work, p, true)
}
