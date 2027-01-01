package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/run"
)

// The machine reports follow atago's --report json, junit, gha and tap: the
// same format names, console as the default, the report alone on stdout and
// no progress markers outside console. Where kago differs, the reason is:
//   - one suite is one spec file and its duration is the sum of its scenarios,
//     because kago runs scenarios, not suites, on its workers;
//   - a kago assertion is one message, not atago's expected and actual pair,
//     so a failure carries it in error, with code for a registered diagnostic;
//   - failures add index, the failing step's position in steps, and a failed
//     shot adds changed_percent and threshold_percent, because a shot compares
//     pixels and those numbers are its expected and actual values;
//   - forced_stop on a scenario, a system-err in junit, a warning in gha and a
//     comment in tap report an application kago had to signal; atago's
//     processes exit, and this follows its failed-teardown pattern: visible,
//     without changing the verdict;
//   - json adds artifacts_dir, the directory every artifact path is relative
//     to, because kago always writes one (default .kago) and atago only with
//     --artifacts-dir; the text formats print absolute paths, as the console;
//   - gha annotations carry file and line, the scenario's line, so a failure
//     lands on the spec; junit testcases carry file and line for the same reason;
//   - the console's Trace line is left out, as atago writes nothing besides
//     the report; report.html stays in the --artifacts-dir directory.

// reportFormat is a --report value; the names are atago's.
type reportFormat string

const (
	formatConsole reportFormat = "console"
	formatJSON    reportFormat = "json"
	formatJUnit   reportFormat = "junit"
	formatGHA     reportFormat = "gha"
	formatTAP     reportFormat = "tap"
)

// reportFormats lists every --report value in the order help shows them.
var reportFormats = []reportFormat{formatConsole, formatJSON, formatJUnit, formatGHA, formatTAP}

// parseFormat accepts a --report value and rejects others with atago's wording.
func parseFormat(value string) (reportFormat, error) {
	for _, f := range reportFormats {
		if string(f) == value {
			return f, nil
		}
	}
	return "", diag.Invocation.Errorf("unknown --report %q (want console, json, junit, gha, or tap)", value)
}

// suiteResult is one spec file's scenarios with their results, in run order.
type suiteResult struct {
	label   string
	path    string
	jobs    []run.Job
	results []result.Result
}

// groupSuites groups the results by spec file in the order the files were selected.
func groupSuites(jobs []run.Job, results []result.Result) []suiteResult {
	var suites []suiteResult
	index := map[string]int{}
	for i, j := range jobs {
		at, ok := index[j.Suite.Path]
		if !ok {
			at = len(suites)
			index[j.Suite.Path] = at
			suites = append(suites, suiteResult{label: j.Suite.Suite.Name, path: filepath.ToSlash(j.Suite.Path)})
		}
		suites[at].jobs = append(suites[at].jobs, j)
		suites[at].results = append(suites[at].results, results[i])
	}
	return suites
}

// statusName is atago's status word.
func statusName(s status) string {
	return [...]string{"passed", "failed", "error", "flaky"}[s]
}

// severity orders the statuses for a suite's fold: error over failed over
// flaky over passed.
var severity = [...]int{passed: 0, flaky: 1, failed: 2, errored: 3}

// status folds the scenarios the way atago folds a suite: the most severe.
func (s suiteResult) status() status {
	worst := passed
	for _, r := range s.results {
		if st := statusOf(r); severity[st] > severity[worst] {
			worst = st
		}
	}
	return worst
}

// duration sums the scenario durations; kago has no suite-level clock.
func (s suiteResult) duration() time.Duration {
	var total time.Duration
	for _, r := range s.results {
		total += r.Duration
	}
	return total
}

// renderReport writes a machine report for format to w.
func renderReport(w io.Writer, format reportFormat, jobs []run.Job, results []result.Result, s summary) error {
	suites := groupSuites(jobs, results)
	switch format {
	case formatJSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(buildJSON(suites, s.dir, s.allowFlaky))
	case formatJUnit:
		return writeJUnit(w, buildJUnit(suites, s.dir, s.allowFlaky))
	case formatGHA:
		_, err := io.WriteString(w, ghaText(suites, s.dir, s.allowFlaky))
		return err
	case formatTAP:
		_, err := io.WriteString(w, tapText(suites, s.dir, s.allowFlaky))
		return err
	case formatConsole:
	}
	return fmt.Errorf("report format %q has no writer", format)
}

// diagCode finds the diagnostic code an execution error starts with.
var diagCode = regexp.MustCompile(`^KGO\d{4}`)

type evidenceFile struct{ role, path string }

// evidence lists a step's comparison images in atago's role order.
func evidence(t *result.Trace) []evidenceFile {
	var out []evidenceFile
	for _, a := range []evidenceFile{{"approved", t.Approved}, {"reference", t.Reference}, {"actual", t.Actual}, {"diff", t.Diff}} {
		if a.path != "" {
			out = append(out, a)
		}
	}
	return out
}

// detailText is the plain-text failure body junit, gha and tap carry, in
// atago's Error and Artifact lines, with absolute evidence paths.
func detailText(r result.Result, dir string) string {
	var b strings.Builder
	step, index := failingStep(r)
	if step == nil {
		_, _ = fmt.Fprintf(&b, "Error: %s\n", r.Error)
	} else {
		_, _ = fmt.Fprintf(&b, "Error in step %d (%s): %s\n", index+1, stepKind(step.Step), r.Error)
		for _, e := range evidence(step) {
			_, _ = fmt.Fprintf(&b, "Artifact (%s): %s\n", e.role, filepath.Join(dir, e.path))
		}
	}
	if r.Forced != "" {
		_, _ = fmt.Fprintf(&b, "Forced stop: %s\n", r.Forced)
	}
	return strings.TrimRight(b.String(), "\n")
}

// firstLine is the one-line message of a failure, as atago's failure message attribute.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// ghaText writes one GitHub Actions annotation per failed or errored
// scenario on its spec line, a warning per forced stop of a passing scenario
// and per snapshot update, then atago's summary notice.
func ghaText(suites []suiteResult, dir string, allowFlaky bool) string {
	var b strings.Builder
	var counts [4]int
	total, updated := 0, 0
	for _, s := range suites {
		for i, r := range s.results {
			title := scenarioLabel(s.jobs[i].Suite, r.Name)
			location := fmt.Sprintf("file=%s,line=%d", ghaEscapeProp(s.path), s.jobs[i].Line)
			switch statusOf(r) {
			case failed:
				_, _ = fmt.Fprintf(&b, "::error %s,title=%s::%s\n", location, ghaEscapeProp(title), ghaEscapeData(firstLine(r.Error)+" — "+oneLine(detailText(r, dir))))
			case errored:
				if code := diagCode.FindString(r.Error); code != "" {
					title = code + " " + title
				}
				_, _ = fmt.Fprintf(&b, "::error %s,title=%s::%s\n", location, ghaEscapeProp(title), ghaEscapeData(oneLine(detailText(r, dir))))
			case flaky:
				// An error unless --allow-flaky, matching the exit code.
				kind := "error"
				if allowFlaky {
					kind = "warning"
				}
				_, _ = fmt.Fprintf(&b, "::%s %s,title=%s::%s\n", kind, location, ghaEscapeProp(title), ghaEscapeData("flaky: "+flakyMessage(r, allowFlaky)))
			case passed:
				if r.Forced != "" {
					_, _ = fmt.Fprintf(&b, "::warning %s,title=%s::%s\n", location, ghaEscapeProp(title), ghaEscapeData("forced stop: "+r.Forced))
				}
			}
			counts[statusOf(r)]++
			total++
			updated += r.SnapshotsUpdated
		}
	}
	if updated > 0 {
		_, _ = fmt.Fprintf(&b, "::warning title=kago::%s\n", ghaEscapeData(snapshotsUpdatedText(updated)))
	}
	_, _ = fmt.Fprintf(&b, "::notice title=kago::%s\n", ghaEscapeData(fmt.Sprintf("%d %s: %d passed, %d failed, %d errored, 0 skipped%s%s",
		total, plural(total, "scenario", "scenarios"), counts[passed], counts[failed], counts[errored], flakyCount(counts[flaky]), snapshotSuffix(updated))))
	return b.String()
}

// snapshotsUpdatedText is the sentence gha and tap print after kago snapshot update.
func snapshotsUpdatedText(n int) string {
	return fmt.Sprintf("%d %s updated by kago snapshot update; the approved images were rewritten", n, plural(n, "snapshot", "snapshots"))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func oneLine(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), "\n", "; ")
}

// sanitizeControlBytes folds control bytes and invalid UTF-8 a one-line
// annotation or a YAML block cannot carry, keeping tab and newline, as atago does.
func sanitizeControlBytes(s string) string {
	s = strings.ToValidUTF8(s, "�")
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' {
			return r
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return '�'
		}
		return r
	}, s)
}

// ghaEscapeData escapes a workflow-command message.
func ghaEscapeData(s string) string {
	s = strings.ReplaceAll(s, "%", "%25")
	s = strings.ReplaceAll(s, "\r", "%0D")
	s = strings.ReplaceAll(s, "\n", "%0A")
	return sanitizeControlBytes(s)
}

// ghaEscapeProp escapes a workflow-command property value.
func ghaEscapeProp(s string) string {
	s = ghaEscapeData(s)
	s = strings.ReplaceAll(s, ":", "%3A")
	return strings.ReplaceAll(s, ",", "%2C")
}

// tapText writes a TAP version 13 stream: one point per scenario with a YAML
// diagnostic for a failure, and comments for forced stops and snapshot updates.
func tapText(suites []suiteResult, dir string, allowFlaky bool) string {
	var b strings.Builder
	total, updated := 0, 0
	for _, s := range suites {
		total += len(s.results)
	}
	_, _ = fmt.Fprintf(&b, "TAP version 13\n1..%d\n", total)
	n := 0
	for _, s := range suites {
		for i, r := range s.results {
			n++
			name := tapInline(scenarioLabel(s.jobs[i].Suite, r.Name))
			updated += r.SnapshotsUpdated
			if statusOf(r) == flaky && allowFlaky {
				_, _ = fmt.Fprintf(&b, "ok %d - %s # flaky\n", n, name)
				writeTAPDiagnostic(&b, "flaky: "+flakyMessage(r, true), "")
				continue
			}
			if statusOf(r) == flaky {
				_, _ = fmt.Fprintf(&b, "not ok %d - %s\n", n, name)
				writeTAPDiagnostic(&b, "flaky: "+flakyMessage(r, false), detailText(r, dir))
				continue
			}
			if statusOf(r) == passed {
				_, _ = fmt.Fprintf(&b, "ok %d - %s\n", n, name)
				if r.Forced != "" {
					_, _ = fmt.Fprintf(&b, "# forced stop: %s\n", tapFlatten(r.Forced))
				}
				continue
			}
			_, _ = fmt.Fprintf(&b, "not ok %d - %s\n", n, name)
			writeTAPDiagnostic(&b, firstLine(r.Error), detailText(r, dir))
		}
	}
	if updated > 0 {
		_, _ = fmt.Fprintf(&b, "# %s\n", snapshotsUpdatedText(updated))
	}
	return b.String()
}

func writeTAPDiagnostic(b *strings.Builder, message, body string) {
	b.WriteString("  ---\n")
	_, _ = fmt.Fprintf(b, "  message: %q\n", tapFlatten(message))
	if body != "" {
		b.WriteString("  data: |\n")
		for line := range strings.SplitSeq(body, "\n") {
			_, _ = fmt.Fprintf(b, "    %s\n", sanitizeControlBytes(line))
		}
	}
	b.WriteString("  ...\n")
}

var tapEscaper = strings.NewReplacer(`\`, `\\`, "#", `\#`)

// tapInline flattens s and escapes the backslash and the # that would start a directive.
func tapInline(s string) string {
	return strings.TrimSpace(tapEscaper.Replace(tapFlatten(s)))
}

// tapFlatten collapses s onto one line and folds control bytes.
func tapFlatten(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(sanitizeControlBytes(s))
}

// flakyCount is the summary's count of flaky scenarios, empty for none.
func flakyCount(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(", %d flaky", n)
}
