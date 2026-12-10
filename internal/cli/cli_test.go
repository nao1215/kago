package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/engine"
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
func TestDiscovery(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"b.kago.yaml", "a.kago.yml", "unrelated.yaml", "plan/c.kago.yaml", ".hidden/d.kago.yaml", "__screens__/e.kago.yaml", "bin/f.kago.yaml", "plan/notes.txt"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("bad"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(dir, "b.kago.yaml")
	paths, err := collectSpecFiles([]string{file, dir + "/...", filepath.Join(dir, "unrelated.yaml")})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range paths {
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, filepath.ToSlash(rel))
	}
	// Given order first, then the directory walk without duplicates; no directory is skipped.
	want := []string{"b.kago.yaml", ".hidden/d.kago.yaml", "__screens__/e.kago.yaml", "a.kago.yml", "bin/f.kago.yaml", "plan/c.kago.yaml", "unrelated.yaml"}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Fatalf("got %v want %v", names, want)
	}
	if _, err := collectSpecFiles([]string{filepath.Join(dir, "missing")}); err == nil || err.Error() != fmt.Sprintf("cannot access %q: no such file or directory", filepath.Join(dir, "missing")) {
		t.Fatal(err)
	}
	empty := t.TempDir()
	if _, err := specTargets([]string{empty}); err == nil || err.Error() != fmt.Sprintf("no *.kago.yaml (or *.kago.yml) files found in %q", empty) {
		t.Fatal(err)
	}
	if _, err := loadJobs([]string{dir}, ""); err == nil {
		t.Fatal("invalid spec accepted")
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

func TestNormalizedMetricCollisions(t *testing.T) {
	dir := t.TempDir()
	source := `version: "1"
app: {command: app, size: [8, 8]}
scenarios:
  - name: Case
    steps: [{key: x, record: op}]
  - name: case
    steps: [{key: x, record: other}]
`
	path := filepath.Join(dir, "case.kago.yaml")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadJobs([]string{path}, ""); err == nil {
		t.Fatal("normalized collision accepted")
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

// TestSiblingScenarioCollision refuses a run whose spec shares a scenario
// name with another spec file of its directory, selected or not: both would
// use one directory of approved images.
func TestSiblingScenarioCollision(t *testing.T) {
	dir := t.TempDir()
	source := "version: '1'\napp: {command: app, size: [8, 8]}\nscenarios: [{name: smoke, steps: [{shot: initial}]}]\n"
	for _, name := range []string{"login.kago.yaml", "settings.kago.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, err := loadJobs([]string{filepath.Join(dir, "login.kago.yaml")}, "")
	if err == nil || !strings.Contains(err.Error(), "settings.kago.yaml:3: scenario smoke is also defined at "+filepath.Join(dir, "login.kago.yaml")+":3") {
		t.Fatal(err)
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
	passing, failing := engine.Result{}, engine.Result{Error: "mismatch"}
	errored := engine.Result{Error: "KGO4002: launch", Execution: true}
	unsaved := engine.Result{Error: "KGO5001: read-only", Execution: true, Output: true}
	for want, results := range map[int][]engine.Result{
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

// The agent skill under skills/kago is read by coding agents, which copy its
// commands verbatim. Its yaml blocks are loaded by hygiene rule K037; this
// test checks its commands. Every `kago` line of a ```shell block and every
// inline `kago ...` span is run in an empty directory: a renamed subcommand
// or flag fails with KGO3001 there, while a run that only finds no spec
// files is fine. A ```text block marked <!-- verify: output --> must equal
// the output of the last command of the shell block before it.

// skillDir is the skill's directory, from this package's directory.
const skillDir = "../../skills/kago"

var (
	skillFenceRe  = regexp.MustCompile("(?m)^(.*)\n```([a-z]*)\n((?s:.*?))^```$")
	skillInlineRe = regexp.MustCompile("`(kago [^`]+)`")
)

func TestSkillCommands(t *testing.T) {
	skill := os.DirFS(skillDir)
	pages, err := fs.Glob(skill, "*.md")
	if err == nil {
		var refs []string
		refs, err = fs.Glob(skill, "references/*.md")
		pages = append(pages, refs...)
	}
	if err != nil || len(pages) < 2 {
		t.Fatalf("skill pages under %s: %v %v", skillDir, pages, err)
	}
	texts := map[string]string{}
	for _, page := range pages {
		data, err := fs.ReadFile(skill, page)
		if err != nil {
			t.Fatal(err)
		}
		texts[page] = strings.ReplaceAll(string(data), "\r\n", "\n")
	}
	t.Chdir(t.TempDir())
	commands, outputs := 0, 0
	for _, page := range pages {
		text := texts[page]
		var last string
		for _, m := range skillFenceRe.FindAllStringSubmatch(text, -1) {
			switch m[2] {
			case "shell":
				last = ""
				for line := range strings.SplitSeq(m[3], "\n") {
					line, _, _ = strings.Cut(line, " #")
					if fields := strings.Fields(line); len(fields) > 0 && fields[0] == "kago" {
						last = skillRun(t, page, fields[1:])
						commands++
					}
				}
			case "text":
				if strings.TrimSpace(m[1]) != "<!-- verify: output -->" {
					continue
				}
				if last == "" {
					t.Errorf("%s: an output block without a kago command before it", page)
				} else if strings.TrimSpace(last) != strings.TrimSpace(m[3]) {
					t.Errorf("%s: the output block differs from the command's output:\n%s", page, last)
				}
				outputs++
			}
		}
		for _, m := range skillInlineRe.FindAllStringSubmatch(text, -1) {
			skillRun(t, page, strings.Fields(m[1])[1:])
			commands++
		}
	}
	if commands == 0 || outputs == 0 {
		t.Fatalf("found %d commands and %d output blocks; the parser or the pages are wrong", commands, outputs)
	}
}

// skillRun runs one command of the skill and returns its output.
func skillRun(t *testing.T, page string, args []string) string {
	t.Helper()
	var out, stderr bytes.Buffer
	code := Run(context.Background(), args, &out, &stderr)
	if strings.HasPrefix(stderr.String(), "KGO3001") || code == 5 {
		t.Errorf("%s: kago %s: exit %d: %s", page, strings.Join(args, " "), code, stderr.String())
	}
	return out.String()
}
