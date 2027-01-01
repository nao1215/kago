package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

func TestReportEscapesContent(t *testing.T) {
	dir := t.TempDir()
	r := result.Result{Name: "<script>alert(1)</script>", Error: "<img src=x onerror=alert(1)>", Steps: []result.Trace{{AfterState: map[string]any{"window_title": "<script>dialog</script>", "window": 42}}}}
	if err := Write(dir, []result.Result{r}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The caller supplies a local spec, baseline or artifact path to this file operation.
	data, err := os.ReadFile(filepath.Join(dir, "report.html"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), r.Name) || !strings.Contains(string(data), "&lt;script&gt;") {
		t.Fatal("report did not escape scenario text")
	}
	if !strings.Contains(string(data), "window_title") || !strings.Contains(string(data), "&lt;script&gt;dialog&lt;/script&gt;") {
		t.Fatal("driver target missing or unescaped")
	}
	if err := Write(filepath.Join(dir, "report.html", "child"), nil); err == nil {
		t.Fatal("write failure hidden")
	}
}

// TestReportReplaceFailure proves a report that cannot replace its file fails
// and leaves neither a partial report nor its temporary file behind.
func TestReportReplaceFailure(t *testing.T) {
	dir := t.TempDir()
	// A non-empty directory where report.json goes cannot be renamed over.
	if err := os.MkdirAll(filepath.Join(dir, "report.json", "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, []result.Result{{Name: "case"}}); err == nil {
		t.Fatal("report replaced a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "report.json" {
			t.Fatalf("left %s behind", entry.Name())
		}
	}
}

func TestReportMeasurements(t *testing.T) {
	dir := t.TempDir()
	rss := uint64(8192)
	res := result.Result{Name: "case", RSSEnd: &rss, Steps: []result.Trace{{Measurement: &result.Measurement{Name: "case.op", Duration: 25 * time.Millisecond, RSS: 4096}}}}
	if err := Write(dir, []result.Result{res}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The report is inside the test-owned directory.
	page, err := os.ReadFile(filepath.Join(dir, "report.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"case.op", "25ms", "4096 bytes", "8192 bytes"} {
		if !strings.Contains(string(page), want) {
			t.Fatal("measurement absent", want)
		}
	}
}

func TestReportPreservesIndividualSamples(t *testing.T) {
	dir := t.TempDir()
	res := result.Result{Name: "case", Error: "later failure"}
	for i, elapsed := range []time.Duration{26 * time.Millisecond, 520 * time.Millisecond, 27 * time.Millisecond} {
		res.Steps = append(res.Steps, result.Trace{Measurement: &result.Measurement{Name: "case.filter", Sample: i + 1, Duration: elapsed, RSS: 4096}})
	}
	if err := Write(dir, []result.Result{res}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The report is inside the test-owned directory.
	data, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded []result.Result
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, []result.Result{res}) {
		t.Fatal("report aggregated or lost individual samples", string(data))
	}
	if metrics := measurements(decoded); metrics[0].Value != float64(27*time.Millisecond) {
		t.Fatal("metrics median changed", metrics)
	}
}

func TestReportDurationRoundTrip(t *testing.T) {
	dir := t.TempDir()
	step := spec.Step{Wait: &spec.Wait{StableFor: dur("1500ms"), Timeout: dur("2s")}}
	if err := Write(dir, []result.Result{{Name: "case", Steps: []result.Trace{{Step: step}}}}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The report is inside the test-owned directory.
	data, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"stable_for": "1500ms"`) {
		t.Fatalf("duration spelling not kept:\n%s", data)
	}
	var results []result.Result
	if err := json.Unmarshal(data, &results); err != nil || !reflect.DeepEqual(results[0].Steps[0].Step, step) {
		t.Fatal("report did not decode back", err)
	}
	var d spec.Duration
	for _, bad := range []string{`"0s"`, `5`, `"x"`} {
		if json.Unmarshal([]byte(bad), &d) == nil {
			t.Fatal("accepted", bad)
		}
	}
}

// dur is the spec duration text parses to.
func dur(text string) spec.Duration {
	var d spec.Duration
	if err := d.UnmarshalJSON([]byte(strconv.Quote(text))); err != nil {
		panic(err)
	}
	return d
}

func TestReferenceLabel(t *testing.T) {
	dir := t.TempDir()
	r := result.Result{Steps: []result.Trace{{Reference: "before.png", Actual: "after.png", Diff: "diff.png"}}}
	if err := Write(dir, []result.Result{r}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The report is inside the test-owned directory.
	data, err := os.ReadFile(filepath.Join(dir, "report.html"))
	if err != nil || !strings.Contains(string(data), `href="before.png">Reference</a>`) || strings.Contains(string(data), ">Approved</a>") {
		t.Fatalf("reference labelled as an approval: %s, %v", data, err)
	}
}
