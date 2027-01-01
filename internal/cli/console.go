package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/run"
	"github.com/nao1215/kago/internal/spec"
)

// The console report follows atago's: a live marker per scenario, a block per
// scenario that did not pass, the tally line. Where it differs, the reason is:
//   - a FAILED block carries the failing step and its message on one line and
//     lists the approved, actual and diff images under Artifacts, instead of
//     atago's Step, Expected and Actual sections: a shot compares pixels, and
//     the images are its expected and actual values;
//   - FORCED STOP marks a passing scenario whose application kago had to
//     signal, which atago has no counterpart for, since its processes exit;
//   - the Trace line follows the tally because the HTML trace is kago's.

// ANSI codes of the console report, the ones atago uses.
const (
	cReset  = "\x1b[0m"
	cBold   = "\x1b[1m"
	cGreen  = "\x1b[32m"
	cRed    = "\x1b[31m"
	cYellow = "\x1b[33m"
)

// status classifies a scenario the way atago's console does.
type status int

const (
	passed status = iota
	failed
	errored
	flaky
)

func statusOf(r result.Result) status {
	switch {
	case r.Flaky:
		return flaky
	case r.Error == "":
		return passed
	case r.Execution:
		return errored
	default:
		return failed
	}
}

// colorOn reports whether w is a terminal and NO_COLOR is unset, so color is
// never written into a pipe, a file or a captured log.
func colorOn(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// colorize wraps s in code when on.
func colorize(on bool, code, s string) string {
	if !on {
		return s
	}
	return code + s + cReset
}

// progress streams one marker per finished scenario, as atago does:
// . passed, F assertion failure, E execution error. With --parallel the
// markers follow completion order.
type progress struct {
	w     *output
	mu    sync.Mutex
	color bool
	count int
}

func newProgress(w *output) *progress {
	return &progress{w: w, color: colorOn(w.w)}
}

// scenario prints the marker of one finished scenario; it is safe for concurrent use.
func (p *progress) scenario(r result.Result) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.count++
	var marker string
	switch statusOf(r) {
	case passed:
		marker = colorize(p.color, cGreen, ".")
	case failed:
		marker = colorize(p.color, cRed, "F")
	case errored:
		marker = colorize(p.color, cBold+cRed, "E")
	case flaky:
		marker = colorize(p.color, cYellow, "f")
	}
	p.w.print(marker)
}

// done ends the marker line once any marker was printed.
func (p *progress) done() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.count > 0 {
		p.w.print("\n")
	}
}

// summary is what the console report needs besides the scenario results.
type summary struct {
	// dir is the trace directory the evidence paths are relative to.
	dir     string
	elapsed time.Duration
	color   bool
	// allowFlaky is --allow-flaky: a flaky scenario does not fail the run.
	allowFlaky bool
}

// writeReport writes a block for every failed, errored or forcibly stopped
// scenario, then atago's tally line and the trace location.
func writeReport(w *output, jobs []run.Job, results []result.Result, s summary) {
	var b strings.Builder
	for i, r := range results {
		writeDetail(&b, s, jobs[i].Suite, r)
	}
	writeSummary(&b, s, results)
	_, _ = fmt.Fprintf(&b, "Trace: %s\n", filepath.Join(s.dir, "report.html"))
	w.print(b.String())
}

// writeDetail prints atago's FAILED or ERROR block for a scenario that did
// not pass. A passing scenario kago had to stop by signal gets a FORCED STOP
// block, as atago keeps an incomplete teardown loud without failing the run.
func writeDetail(b *strings.Builder, s summary, suite *spec.Spec, r result.Result) {
	header := func(label, code string) {
		_, _ = fmt.Fprintf(b, "\n%s %s  (%s)\n", colorize(s.color, code+cBold, label), scenarioLabel(suite, r.Name), filepath.ToSlash(r.Spec))
	}
	switch statusOf(r) {
	case passed:
		if r.Forced != "" {
			header("FORCED STOP:", cYellow)
			_, _ = fmt.Fprintf(b, "  %s\n", r.Forced)
		}
		return
	case failed:
		header("FAILED:", cRed)
	case errored:
		header("ERROR:", cRed)
	case flaky:
		header("FLAKY:", cYellow)
		_, _ = fmt.Fprintln(b, indent(flakyMessage(r, s.allowFlaky)))
		for _, run := range r.EarlierRuns {
			_, _ = fmt.Fprintf(b, "  earlier run: %s\n", filepath.Join(s.dir, run))
		}
		if r.Error == "" {
			return
		}
	}
	step, index := failingStep(r)
	message := r.Error
	if step != nil {
		message = fmt.Sprintf("step %d (%s): %s", index+1, stepKind(step.Step), message)
	}
	_, _ = fmt.Fprintln(b, indent(message))
	if r.Attempts > 1 && statusOf(r) != flaky {
		_, _ = fmt.Fprintf(b, "  failed all %d runs\n", r.Attempts)
		for _, run := range r.EarlierRuns {
			_, _ = fmt.Fprintf(b, "  earlier run: %s\n", filepath.Join(s.dir, run))
		}
	}
	if r.Forced != "" {
		_, _ = fmt.Fprintf(b, "  forced stop: %s\n", r.Forced)
	}
	if step == nil {
		return
	}
	if artifacts := evidence(step); len(artifacts) > 0 {
		_, _ = fmt.Fprint(b, "\nArtifacts:\n")
		for _, a := range artifacts {
			_, _ = fmt.Fprintf(b, "  %s: %s\n", a.role, filepath.Join(s.dir, a.path))
		}
	}
}

// scenarioLabel is atago's "suite / scenario"; suite.name is optional in
// kago, and without it the header names the scenario alone.
func scenarioLabel(suite *spec.Spec, name string) string {
	if suite.Suite.Name == "" {
		return name
	}
	return suite.Suite.Name + " / " + name
}

// failingStep returns the first trace that recorded an error and its index.
func failingStep(r result.Result) (*result.Trace, int) {
	for i := range r.Steps {
		if r.Steps[i].Error != "" {
			return &r.Steps[i], i
		}
	}
	return nil, 0
}

// stepKind names a step by its action key.
func stepKind(s spec.Step) string {
	switch {
	case s.Resize != nil:
		return "resize"
	case s.Remember != nil:
		return "remember"
	case s.SameAs != "":
		return "same_as"
	case s.Shot != nil:
		return "shot"
	case s.Wait != nil:
		return "wait"
	case s.Burst != nil:
		return "burst"
	case s.Exec != nil:
		return "exec"
	case s.Clipboard != nil:
		return "clipboard"
	case s.Restart != nil:
		return "restart"
	}
	if kind := s.Input().Kind; kind != "" {
		return string(kind)
	}
	return "step"
}

// writeSummary prints atago's tally line. kago has no skip condition, so the
// skipped column is always 0; it stays so the line reads as atago's does.
func writeSummary(b *strings.Builder, s summary, results []result.Result) {
	var counts [4]int
	updated := 0
	for _, r := range results {
		counts[statusOf(r)]++
		updated += r.SnapshotsUpdated
	}
	verdict, code := "PASSED", cGreen
	if counts[failed] > 0 || counts[errored] > 0 || counts[flaky] > 0 && !s.allowFlaky {
		verdict, code = "FAILED", cRed
	}
	noun := "scenarios"
	if len(results) == 1 {
		noun = "scenario"
	}
	_, _ = fmt.Fprintf(b, "\n%s  %d %s: %d passed, %d failed, %d errored, 0 skipped%s%s (%s)\n",
		colorize(s.color, code+cBold, verdict), len(results), noun,
		counts[passed], counts[failed], counts[errored], flakyCount(counts[flaky]), snapshotSuffix(updated), s.elapsed.Round(time.Millisecond))
}

// snapshotSuffix names the approved images a snapshot update wrote, in atago's words.
func snapshotSuffix(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return ", 1 snapshot updated"
	default:
		return fmt.Sprintf(", %d snapshots updated", n)
	}
}

func indent(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "  " + l
	}
	return strings.Join(lines, "\n")
}

// flakyMessage says how a flaky scenario's runs ended and whether that fails
// the run.
func flakyMessage(r result.Result, allowFlaky bool) string {
	message := fmt.Sprintf("passed %d of %d runs", r.Passes, r.Attempts)
	for _, code := range r.EarlierCodes {
		if code == diag.StaleFrame.String() {
			message += " (an earlier shot reported " + code + ", no visible change after input)"
			break
		}
	}
	if !allowFlaky {
		message += "; a flaky scenario fails the run unless --allow-flaky"
	}
	return message
}
