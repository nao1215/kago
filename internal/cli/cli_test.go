package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver/platform"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/result"
)

func TestExitCodes(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
	}{{nil, 0}, {[]string{"explain", "--help"}, 0}, {[]string{"explain", "-h"}, 0}, {[]string{"help"}, 0}, {[]string{"version"}, 0}, {[]string{"unknown"}, 3}, {[]string{"snapshot"}, 3}, {[]string{"run", "--parallel", "0"}, 3}, {[]string{"run", "--bad"}, 3}, {[]string{"run", "--update-snapshots"}, 3}, {[]string{"snapshot", "update", "--help"}, 0}, {[]string{"run", "--help"}, 0}, {[]string{"run", t.TempDir()}, 3}} {
		var out bytes.Buffer
		if got := Run(context.Background(), tc.args, &out, &out); got != tc.code {
			t.Fatalf("%v: %d want %d: %s", tc.args, got, tc.code, out.String())
		}
	}
}
func TestVersion(t *testing.T) {
	saved := Version
	t.Cleanup(func() { Version = saved })
	Version = "v1.2.3"
	var out bytes.Buffer
	// A slice literal here makes gosec G602 trace args[1:] into explain and
	// report an index it cannot reach; strings.Fields builds the same slice.
	if code := Run(context.Background(), strings.Fields("version"), &out, &out); code != 0 || out.String() != "kago v1.2.3\n" {
		t.Fatalf("linker-set version: %d %q", code, out.String())
	}
	Version = "devel"
	if got := version(); got == "" || strings.ContainsAny(got, " \n") {
		t.Fatalf("fallback version %q", got)
	}
}

func TestFormatDiscovery(t *testing.T) {
	dir := t.TempDir()
	source := "version: '1'\napp: {command: app, size: [8, 8]}\nscenarios: [{name: s, steps: [{shot: initial}]}]\n"
	for _, name := range []string{"one.kago.yaml", "nested/two.kago.yml"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if code := Run(context.Background(), []string{"fmt", dir}, &out, &out); code != 0 || strings.Count(out.String(), "version:") != 2 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
}

func TestExplainCaptureAndDependencies(t *testing.T) {
	for code, want := range map[string]string{"KGO4003": "allow_blank", "KGO4004": "packages the error names", "KGO4005": "app.size"} {
		var out bytes.Buffer
		if status := Run(context.Background(), []string{"explain", code}, &out, &out); status != 0 || !strings.Contains(out.String(), want) {
			t.Fatalf("%s: exit %d: %s", code, status, out.String())
		}
	}
}

// failingWriter fails every write, as stdout redirected to /dev/full does.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestOutputWriteFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.kago.yaml")
	if err := os.WriteFile(path, []byte("version: '1'\napp: {command: app, size: [8, 8]}\nscenarios: [{name: s, steps: [{shot: initial}]}]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"help"}, {"version"}, {"explain"}, {"explain", "KGO5001"}, {"run", "--help"}, {"fmt", path}} {
		var stderr bytes.Buffer
		if code := Run(context.Background(), args, failingWriter{}, &stderr); code != 5 || !strings.HasPrefix(stderr.String(), "KGO5001: ") || !strings.Contains(stderr.String(), "no space left on device") {
			t.Fatalf("%v: exit %d: %q", args, code, stderr.String())
		}
	}
	// A failed stderr keeps the exit code of the error it could not report.
	if code := Run(context.Background(), []string{"unknown"}, &bytes.Buffer{}, failingWriter{}); code != 3 {
		t.Fatalf("unknown command with a failed stderr: exit %d", code)
	}
}

// TestInvocationBoundaries checks the smallest accepted invocation of each
// limit: one worker, and snapshot update with no path, which searches the
// working directory instead of printing the usage.
func TestInvocationBoundaries(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{"run", "--parallel", "1", "."}, {"snapshot", "update"}} {
		var out bytes.Buffer
		if code := Run(context.Background(), args, &out, &out); code != 3 || !strings.HasPrefix(out.String(), "KGO3002: no *.kago.yaml") {
			t.Fatalf("%v: exit %d: %q", args, code, out.String())
		}
	}
}

// Every command prints the help for --help and -h and exits 0.
func TestHelpOfEveryCommand(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"run", "--help"}, {"run", "specs", "-h"}, {"snapshot", "--help"}, {"snapshot", "-h"}, {"snapshot", "update", "--help"}, {"fmt", "--help"}, {"fmt", "-h"}, {"explain", "--help"}} {
		var out bytes.Buffer
		if code := Run(context.Background(), args, &out, &out); code != 0 || !strings.HasPrefix(out.String(), "kago — GUI regression spec runner") {
			t.Fatalf("%v: exit %d: %q", args, code, out.String())
		}
	}
}

// --retry-failed and --repeat take sensible counts and apply to kago run only.
func TestRetryOptions(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{"run", "--retry-failed", "-1", "."}, {"run", "--repeat", "0", "."}, {"snapshot", "update", "--retry-failed", "1", "."}, {"snapshot", "update", "--repeat", "2", "."}} {
		var out bytes.Buffer
		if code := Run(context.Background(), args, &out, &out); code != 3 || !strings.HasPrefix(out.String(), "KGO3001: ") || !strings.Contains(out.String(), "--re") {
			t.Fatalf("%v: exit %d: %q", args, code, out.String())
		}
	}
}

// An option after the paths is an option, not a path.
func TestOptionsAfterPaths(t *testing.T) {
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	if code := Run(context.Background(), []string{"run", ".", "--report", "xml"}, &out, &out); code != 3 || !strings.HasPrefix(out.String(), "KGO3001: unknown --report \"xml\"") {
		t.Fatalf("exit %d: %q", code, out.String())
	}
	out.Reset()
	if code := Run(context.Background(), []string{"fmt", ".", "--bogus"}, &out, &out); code != 3 || !strings.Contains(out.String(), "-bogus") {
		t.Fatalf("fmt: exit %d: %q", code, out.String())
	}
}

func TestParseAnywhere(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		paths  []string
		report string
	}{
		{[]string{"a", "--report", "json", "b"}, []string{"a", "b"}, "json"},
		{[]string{"--report=tap", "a"}, []string{"a"}, "tap"},
		{[]string{"a", "--", "--report", "b"}, []string{"a", "--report", "b"}, "console"},
		{nil, nil, "console"},
	} {
		flags := flag.NewFlagSet("t", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		report := flags.String("report", "console", "")
		paths, err := parseAnywhere(flags, tc.args)
		if err != nil || !slices.Equal(paths, tc.paths) || *report != tc.report {
			t.Errorf("%v: paths %q, report %q, err %v; want %q, %q", tc.args, paths, *report, err, tc.paths, tc.report)
		}
	}
}

// TestRunRejectsArtifactsAmongApprovedImages refuses an artifacts directory
// that is the spec directory before any scenario starts, so an ordinary run
// neither replaces an approved image nor creates a missing one.
func TestRunRejectsArtifactsAmongApprovedImages(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.kago.yaml")
	if err := os.WriteFile(path, []byte("version: '1'\napp: {command: app, size: [8, 8]}\nscenarios: [{name: s, steps: [{shot: initial}, {shot: other}]}]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	baselines := filepath.Join(dir, "__screens__", "linux-x11-8x8", "s")
	if err := os.MkdirAll(baselines, 0700); err != nil {
		t.Fatal(err)
	}
	approved := filepath.Join(baselines, "initial.png")
	if err := os.WriteFile(approved, []byte("approved"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := Run(context.Background(), []string{"run", "--artifacts-dir", dir, path}, &out, &out); code != 3 || !strings.Contains(out.String(), "KGO3001") {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	// #nosec G304 -- The approved image lies in the test-owned temporary directory.
	if data, err := os.ReadFile(approved); err != nil || string(data) != "approved" {
		t.Fatalf("approved image changed: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(baselines, "other.png")); !os.IsNotExist(err) {
		t.Fatalf("missing approved image created: %v", err)
	}
}

// TestExitCodeOfResults pins the run exit code: 1 for an assertion failure,
// 4 for an execution error and 5 for a scenario that could not persist its
// output, whatever the order of the scenarios.
func TestExitCodeOfResults(t *testing.T) {
	passing, failing := result.Result{}, result.Result{Error: "mismatch"}
	errored := result.Result{Error: "KGO4002: launch", Execution: true}
	unsaved := result.Result{Error: "KGO5001: read-only", Execution: true, Output: true}
	for want, results := range map[int][]result.Result{
		0: {passing},
		1: {passing, failing},
		4: {failing, errored},
		5: {unsaved, errored, failing},
	} {
		if got := exitCode(results, false); got != want {
			t.Errorf("%+v: exit %d, want %d", results, got, want)
		}
	}
}

// TestFlakyExitAndMessage fails the run on a flaky scenario unless
// --allow-flaky, and names KGO1001 in the message only when an earlier run
// reported a stale frame.
func TestFlakyExitAndMessage(t *testing.T) {
	for _, earlier := range []string{"KGO1001", ""} {
		r := result.Result{Name: "page", Attempts: 2, Passes: 1, Flaky: true, EarlierCodes: map[int]string{1: earlier}}
		if statusOf(r) != flaky || exitCode([]result.Result{r}, false) != 1 || exitCode([]result.Result{r}, true) != 0 {
			t.Fatal("a flaky scenario does not fail the run, or --allow-flaky does not pass it")
		}
		if strings.Contains(flakyMessage(r, false), "KGO1001") != (earlier == "KGO1001") {
			t.Fatalf("earlier code %q: message %q", earlier, flakyMessage(r, false))
		}
	}
}

// TestDefaultParallel runs one scenario per two CPUs, from one up to four at
// a time.
func TestDefaultParallel(t *testing.T) {
	for cpus, want := range map[int]int{0: 1, 1: 1, 2: 1, 3: 1, 4: 2, 6: 3, 8: 4, 16: 4, 128: 4} {
		if got := defaultParallel(cpus); got != want {
			t.Errorf("defaultParallel(%d) = %d, want %d", cpus, got, want)
		}
	}
}

// TestMetricsOutputCheckedBeforeTheRun refuses a metrics path that cannot be
// written before a scenario runs, not after every one of them did.
func TestMetricsOutputCheckedBeforeTheRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.kago.yaml")
	source := "version: '1'\napp: {command: kago-no-such-program, size: [8, 8]}\nscenarios: [{name: one, steps: [{key: x}]}]\n"
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	artifacts := filepath.Join(dir, "artifacts")
	var out, stderr bytes.Buffer
	code := Run(context.Background(), []string{"run", "--artifacts-dir", artifacts, "--metrics-out", path, path}, &out, &stderr)
	if code != diag.Output.ExitCode() || !strings.Contains(stderr.String(), "is not a himorime-metrics/1 file") || out.Len() != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}
	if _, err := os.Stat(artifacts); !os.IsNotExist(err) {
		t.Fatal("a scenario ran before the metrics output was refused:", err)
	}
}

// TestParallelism refuses --parallel above 1 for a driver that drives the
// one shared desktop instead of running its scenarios one at a time unasked,
// accepts it when --metrics-out makes the run serial anyway, and keeps
// --parallel for a driver with a private display.
func TestParallelism(t *testing.T) {
	serial, private := platform.Selected{Serial: true}, platform.Selected{}
	for _, tc := range []struct {
		selected       platform.Selected
		parallel       int
		given, metrics bool
		want           int
	}{
		{serial, 1, true, false, 1},
		{serial, 4, false, false, 1},
		{serial, 8, true, true, 1},
		{private, 4, false, false, 4},
		{private, 4, true, true, 1},
	} {
		if got, err := parallelism(tc.selected, tc.parallel, tc.given, tc.metrics); err != nil || got != tc.want {
			t.Fatalf("%+v: %d %v, want %d", tc, got, err, tc.want)
		}
	}
	_, err := parallelism(serial, 2, true, false)
	if code, ok := diag.Of(err); !ok || code.ExitCode() != 3 || !strings.HasPrefix(err.Error(), "KGO3001: --parallel 2: this driver sends real input to the one interactive desktop") {
		t.Fatalf("%v", err)
	}
}

// TestVarsWithoutDisplayValue refuses a spec whose var has no value for the
// selected display before any scenario starts.
func TestVarsWithoutDisplayValue(t *testing.T) {
	selected, err := platform.Select(platform.Options{Display: platform.DisplayX11})
	if err != nil {
		t.Skip("kago has no driver for this system:", err)
	}
	other := gui.DisplayMacOS
	if selected.Display == other {
		other = gui.DisplayWindows
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "vars.kago.yaml")
	source := "version: '1'\nvars: {top: {" + string(other) + ": 36}}\napp: {command: kago-no-such-app, size: [320, 240]}\nscenarios: [{name: s, steps: [{click: [1, '${top}']}]}]\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code := Run(context.Background(), []string{"run", "--artifacts-dir", filepath.Join(dir, "trace"), path}, &out, &out)
	want := `vars.kago.yaml:4: s: click: "${top}": var top has no value for display ` + string(selected.Display) + ` (it has values for ` + string(other) + `)`
	if code != 2 || !strings.Contains(out.String(), want) {
		t.Fatalf("exit %d: %q, want %q", code, out.String(), want)
	}
	if _, err := os.Stat(filepath.Join(dir, "trace")); !os.IsNotExist(err) {
		t.Fatal("the run started before the vars were evaluated:", err)
	}
}

func TestStaleFrameFlag(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"run", ".", "--retry-failed", "stale-frame"}, "KGO3002"},
		{[]string{"run", "--retry-failed=stale-frame", "--repeat", "2"}, "KGO3001"},
		{[]string{"snapshot", "update", "--retry-failed", "stale-frame"}, "KGO3001"},
	} {
		var out strings.Builder
		if exit := Run(t.Context(), tc.args, &out, &out); exit != 3 || !strings.HasPrefix(out.String(), tc.code) {
			t.Fatalf("%v exited %d with %q", tc.args, exit, out.String())
		}
	}
}
