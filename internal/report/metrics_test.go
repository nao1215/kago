package report

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/nao1215/kago/internal/result"
	"pgregory.net/rapid"
)

func TestMetricsContract(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile("testdata/himorime-metrics.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "metrics.json")
	rapid.Check(t, func(t *rapid.T) {
		values := rapid.SliceOfN(rapid.Int64Range(1, 1000000000), 1, 20).Draw(t, "samples")
		rss := uint64(4096)
		res := result.Result{Name: "Case", RSSEnd: &rss}
		for _, value := range values {
			// #nosec G115 -- The generator restricts value to 0..1000000000.
			res.Steps = append(res.Steps, result.Trace{Measurement: &result.Measurement{Name: "case.op", Duration: time.Duration(value), RSS: uint64(value)}})
		}
		if err := WriteMetrics(path, []result.Result{res}); err != nil {
			t.Fatal(err)
		}
		// #nosec G304 -- The metrics file is inside the test directory.
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var document any
		if err := json.Unmarshal(data, &document); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(document); err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		var metrics struct {
			Metrics []struct{ Name string }
		}
		if err := json.Unmarshal(data, &metrics); err != nil {
			t.Fatal(err)
		}
		for _, metric := range metrics.Metrics {
			name := metric.Name
			if seen[name] {
				t.Fatal("duplicate metric", name)
			}
			seen[name] = true
		}
		reverse := append([]result.Trace(nil), res.Steps...)
		for i, j := 0, len(reverse)-1; i < j; i, j = i+1, j-1 {
			reverse[i], reverse[j] = reverse[j], reverse[i]
		}
		again := res
		again.Steps = reverse
		if !reflect.DeepEqual(measurements([]result.Result{res}), measurements([]result.Result{again})) {
			t.Fatal("median depends on order")
		}
	})
}

func TestMetricBoundaries(t *testing.T) {
	if median([]float64{1, 9, 3, 5}) != 4 || median([]float64{9, 1, 3}) != 3 {
		t.Fatal("wrong median")
	}
	if median([]float64{math.MaxFloat64, math.MaxFloat64}) != math.MaxFloat64 {
		t.Fatal("median overflow")
	}
	stale := filepath.Join(t.TempDir(), "metrics.json")
	if err := os.WriteFile(stale, []byte(`{"format": "himorime-metrics/1", "metrics": []}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := WriteMetrics(stale, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale measurements survived failed startup")
	}

	rss := uint64(1)
	dir := t.TempDir()
	if err := WriteMetrics(dir, []result.Result{{Name: "ok", RSSEnd: &rss}}); err == nil {
		t.Fatal("directory overwritten")
	}
	// Without samples there is nothing to write: an absent output stays
	// absent, and a directory at the output path is refused, not removed.
	missing := filepath.Join(t.TempDir(), "metrics.json")
	if err := WriteMetrics(missing, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatal("metrics written without samples", err)
	}
	if err := WriteMetrics(dir, nil); err == nil || !strings.Contains(err.Error(), "metrics output is a directory") {
		t.Fatalf("directory output without samples: %v", err)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatal("directory output removed", err)
	}
}

// TestMetricsOutputKeepsAForeignFile proves --metrics-out replaces or
// removes only an empty file or earlier metrics: a file of other content,
// such as a spec given as the output by mistake, is kept and refused,
// whether or not the run measured anything.
func TestMetricsOutputKeepsAForeignFile(t *testing.T) {
	rss := uint64(1)
	measured := []result.Result{{Name: "ok", RSSEnd: &rss}}
	for _, test := range []struct {
		name    string
		content string
		results []result.Result
		keep    bool
	}{
		{name: "spec without samples", content: "version: \"1\"\n", keep: true},
		{name: "spec with samples", content: "version: \"1\"\n", results: measured, keep: true},
		{name: "other JSON", content: `{"format": "other"}`, keep: true},
		{name: "empty file", content: ""},
		{name: "earlier metrics with samples", content: `{"format": "himorime-metrics/1", "metrics": []}`, results: measured},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "out")
			if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			err := WriteMetrics(path, test.results)
			// #nosec G304 -- The path lies in the test-owned temporary directory.
			data, readErr := os.ReadFile(path)
			if !test.keep {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			want := "metrics output " + path + " is not a himorime-metrics/1 file; choose another path or remove it"
			if err == nil || err.Error() != want {
				t.Fatalf("error %v, want %q", err, want)
			}
			if readErr != nil || string(data) != test.content {
				t.Fatalf("file changed: %q, %v", data, readErr)
			}
		})
	}
}
