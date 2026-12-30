package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/run"
	"github.com/nao1215/kago/internal/spec"
)

var updateGolden = flag.Bool("update", false, "rewrite the report golden files")

// reportCases are the runs every format is checked against.
func reportCases() map[string]struct {
	jobs    []run.Job
	results []result.Result
} {
	demo := &spec.Spec{Suite: spec.Suite{Name: "demo"}, Path: "e2e/app.kago.yaml"}
	plain := &spec.Spec{Path: "e2e/other.kago.yaml"}
	key, changed, limit := "Return", 0.5, 0.05
	shot := spec.Step{Shot: &spec.Shot{Name: "state"}}
	mismatch := result.Result{Name: "pixels", Spec: demo.Path, Duration: 1500 * time.Millisecond, Error: "state: 0.5% changed exceeds 0.05%", Steps: []result.Trace{
		{Step: spec.Step{Key: &key}, Duration: 250 * time.Millisecond},
		{Step: shot, Duration: 1250 * time.Millisecond, Error: "state: 0.5% changed exceeds 0.05%", Approved: "pixels/state-approved.png", Actual: "pixels/state-actual.png", Diff: "pixels/state-diff.png", ChangedPercent: &changed, ThresholdPercent: &limit},
	}}
	ok := result.Result{Name: "launch", Spec: demo.Path, Duration: 750 * time.Millisecond, Steps: []result.Trace{{Step: shot, Duration: 750 * time.Millisecond}}}
	return map[string]struct {
		jobs    []run.Job
		results []result.Result
	}{
		"failure": {[]run.Job{{Suite: demo, Line: 6}, {Suite: demo, Line: 9}}, []result.Result{ok, mismatch}},
		"mixed": {
			[]run.Job{{Suite: demo, Line: 6}, {Suite: plain, Line: 4}, {Suite: plain, Line: 8}, {Suite: demo, Line: 9}},
			[]result.Result{
				{Name: "quit", Spec: demo.Path, Duration: time.Second, Forced: "kago sent SIGTERM"},
				{Name: "start #1, 100%: \x1b[31mred", Spec: plain.Path, Duration: 2 * time.Second, Execution: true, Error: "KGO4002: launch failed\nexec: \"app\": not found (kago explain KGO4002)", Forced: "kago sent SIGKILL"},
				{Name: "wait", Spec: plain.Path, Duration: 3 * time.Second, Execution: true, Error: "KGO4002: timed out", Steps: []result.Trace{
					{Step: spec.Step{Wait: &spec.Wait{}}, Duration: 3 * time.Second, Error: "KGO4002: timed out"},
				}},
				{Name: "growth", Spec: demo.Path, Duration: time.Second, Error: "assert.rss_growth: grew 3x"},
			},
		},
		"update": {[]run.Job{{Suite: demo, Line: 6}, {Suite: demo, Line: 9}}, []result.Result{
			{Name: "launch", Spec: demo.Path, Duration: time.Second, SnapshotsUpdated: 1},
			{Name: "pixels", Spec: demo.Path, Duration: time.Second, SnapshotsUpdated: 2},
		}},
	}
}

func TestRenderReportGolden(t *testing.T) {
	dir := filepath.Join(string(filepath.Separator), "trace")
	extensions := map[reportFormat]string{formatJSON: "json", formatJUnit: "xml", formatGHA: "gha", formatTAP: "tap"}
	for name, tc := range reportCases() {
		for format, ext := range extensions {
			var out bytes.Buffer
			if err := renderReport(&out, format, tc.jobs, tc.results, summary{dir: dir}); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", "report", name+"."+ext)
			if *updateGolden {
				if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
					t.Fatal(err)
				}
				continue
			}
			// #nosec G304 -- The path names a golden file under testdata.
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if out.String() != string(want) {
				t.Errorf("%s: got\n%s\nwant\n%s", path, out.String(), want)
			}
		}
	}
}

// TestRenderReportParses checks that each machine report is well formed for
// its consumer whatever the scenario names and messages hold.
func TestRenderReportParses(t *testing.T) {
	for name, tc := range reportCases() {
		var out bytes.Buffer
		if err := renderReport(&out, formatJSON, tc.jobs, tc.results, summary{dir: "/trace"}); err != nil {
			t.Fatal(err)
		}
		var doc jsonDocument
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc.SchemaVersion != "1" {
			t.Fatalf("%s json: %v", name, err)
		}
		out.Reset()
		if err := renderReport(&out, formatJUnit, tc.jobs, tc.results, summary{dir: "/trace"}); err != nil {
			t.Fatal(err)
		}
		var root junitTestsuites
		if err := xml.Unmarshal(out.Bytes(), &root); err != nil || root.Tests != len(tc.results) {
			t.Fatalf("%s junit: %v %d", name, err, root.Tests)
		}
		for _, format := range []reportFormat{formatGHA, formatTAP} {
			out.Reset()
			if err := renderReport(&out, format, tc.jobs, tc.results, summary{dir: "/trace"}); err != nil {
				t.Fatal(err)
			}
			for line := range strings.SplitSeq(strings.TrimSuffix(out.String(), "\n"), "\n") {
				if strings.ContainsFunc(line, func(r rune) bool { return r < 0x20 && r != '\t' }) {
					t.Fatalf("%s %s: control byte in %q", name, format, line)
				}
				if format == formatGHA && !strings.HasPrefix(line, "::") {
					t.Fatalf("%s gha: %q is not a workflow command", name, line)
				}
			}
		}
	}
}

func TestParseFormat(t *testing.T) {
	for _, f := range reportFormats {
		if got, err := parseFormat(string(f)); err != nil || got != f {
			t.Fatalf("%s: %v", f, err)
		}
	}
	for _, args := range [][]string{{"run", "--report", "xml"}, {"snapshot", "update", "--report", ""}, {"run", "--report=JSON"}} {
		var stdout, stderr bytes.Buffer
		if code := Run(context.Background(), args, &stdout, &stderr); code != 3 {
			t.Fatalf("%v: exit %d", args, code)
		}
		if stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "KGO3001: unknown --report ") || !strings.Contains(stderr.String(), "(want console, json, junit, gha, or tap)") {
			t.Fatalf("%v: stdout %q stderr %q", args, stdout.String(), stderr.String())
		}
	}
	if err := renderReport(&bytes.Buffer{}, formatConsole, nil, nil, summary{}); err == nil {
		t.Fatal("console has no machine writer")
	}
}

// TestSanitizeControlBytes pins the edges of the C0 and C1 control ranges
// that reports fold, and the neighbours they keep.
func TestSanitizeControlBytes(t *testing.T) {
	in := "\x1f \x20 \x7e \x7f \u0080 \u009f   \t \n \xff"
	want := "� \x20 \x7e � � �   \t \n �"
	if got := sanitizeControlBytes(in); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// TestSuiteTotals checks that the JUnit root adds the errors of every suite
// and that a suite keeps an error when a failure follows it.
func TestSuiteTotals(t *testing.T) {
	a := &spec.Spec{Path: "a.kago.yaml"}
	b := &spec.Spec{Path: "b.kago.yaml"}
	broken := result.Result{Name: "broken", Execution: true, Error: "KGO4002: launch failed"}
	differs := result.Result{Name: "differs", Error: "state: 1% changed exceeds 0%"}
	suites := groupSuites([]run.Job{{Suite: a, Line: 1}, {Suite: a, Line: 2}, {Suite: b, Line: 1}}, []result.Result{broken, differs, broken})
	if got := suites[0].status(); got != errored {
		t.Fatalf("suite with an error then a failure: %s", statusName(got))
	}
	root := buildJUnit(suites, "/trace", false)
	if root.Errors != 2 || root.Failures != 1 || root.Tests != 3 {
		t.Fatalf("root errors %d failures %d tests %d, want 2 1 3", root.Errors, root.Failures, root.Tests)
	}
}

// TestFlakyReports checks that every report fails a flaky scenario as the
// exit code does, and records it without failing under --allow-flaky.
func TestFlakyReports(t *testing.T) {
	s := &spec.Spec{Path: "a.kago.yaml"}
	recovered := result.Result{Name: "recovered", Attempts: 2, Passes: 1, Flaky: true, EarlierRuns: []string{"recovered.attempt-1"}}
	suites := groupSuites([]run.Job{{Suite: s, Line: 3}}, []result.Result{recovered})
	for _, allow := range []bool{false, true} {
		doc := buildJSON(suites, "/trace", allow)
		if doc.Suites[0].Scenarios[0].Status != "flaky" || (len(doc.Suites[0].Failures) == 0) == !allow {
			t.Fatalf("allow %t: json %+v", allow, doc.Suites[0])
		}
		root := buildJUnit(suites, "/trace", allow)
		tc := root.Suites[0].Testcases[0]
		if (tc.Failure == nil) != allow || (tc.FlakyFailure == nil) == allow || root.Failures != map[bool]int{false: 1, true: 0}[allow] {
			t.Fatalf("allow %t: junit %+v", allow, tc)
		}
		gha := ghaText(suites, "/trace", allow)
		if !strings.HasPrefix(gha, map[bool]string{false: "::error ", true: "::warning "}[allow]) || !strings.Contains(gha, "passed 1 of 2 runs") || !strings.Contains(gha, ", 1 flaky") {
			t.Fatalf("allow %t: gha %q", allow, gha)
		}
		tap := tapText(suites, "/trace", allow)
		if strings.Contains(tap, "not ok 1") == allow || !strings.Contains(tap, "flaky: passed 1 of 2 runs") {
			t.Fatalf("allow %t: tap %q", allow, tap)
		}
		var console strings.Builder
		writeSummary(&console, summary{allowFlaky: allow}, []result.Result{recovered})
		if strings.Contains(console.String(), "FAILED") == allow || !strings.Contains(console.String(), "0 passed, 0 failed, 0 errored, 0 skipped, 1 flaky") {
			t.Fatalf("allow %t: console %q", allow, console.String())
		}
	}
}

// TestConsoleNamesEveryRunOfAFailure checks that a scenario that failed
// every retry says so and points at each earlier run's trace.
func TestConsoleNamesEveryRunOfAFailure(t *testing.T) {
	failing := result.Result{Name: "always", Error: "shot: 1% changed exceeds 0%", Attempts: 2, EarlierRuns: []string{"always.attempt-1"}}
	var b strings.Builder
	writeDetail(&b, summary{dir: "/trace"}, &spec.Spec{Path: "a.kago.yaml"}, failing)
	if !strings.Contains(b.String(), "failed all 2 runs") || !strings.Contains(b.String(), "earlier run: /trace/always.attempt-1") {
		t.Fatalf("console %q", b.String())
	}
}
