package report

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/nao1215/kago/internal/fsutil"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

// metric is a himorime version-one observation; durations are nanoseconds.
type metric struct {
	// Name is unique within a metrics file.
	Name string `json:"name"`
	// Kind identifies the value's unit.
	Kind string `json:"kind"`
	// Value is finite and nonnegative.
	Value float64 `json:"value"`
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

func measurements(results []result.Result) []metric {
	values := map[string][]float64{}
	kinds := map[string]string{}
	for _, res := range results {
		for _, trace := range res.Steps {
			if m := trace.Measurement; m != nil {
				values[m.Name] = append(values[m.Name], float64(m.Duration))
				kinds[m.Name] = "duration"
				values[m.Name+".rss"] = append(values[m.Name+".rss"], float64(m.RSS))
				kinds[m.Name+".rss"] = "bytes"
			}
		}
		if res.RSSEnd != nil {
			name := spec.MetricName(res.Name, "rss_end")
			values[name] = []float64{float64(*res.RSSEnd)}
			kinds[name] = "bytes"
		}
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)
	metrics := make([]metric, 0, len(names))
	for _, name := range names {
		metrics = append(metrics, metric{Name: name, Kind: kinds[name], Value: median(values[name])})
	}
	return metrics
}

// metricsFormat identifies the himorime protocol version of the metrics file.
const metricsFormat = "himorime-metrics/1"

// WriteMetrics atomically writes median observations, or removes stale output
// if no samples exist. An existing output is replaced or removed only when it
// is empty or holds earlier metrics.
func WriteMetrics(path string, results []result.Result) error {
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
		Metrics []metric `json:"metrics"`
	}{metricsFormat, metrics}, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteBytes(path, append(data, '\n'))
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
