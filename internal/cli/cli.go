// Package cli wires the engine to the selected platform driver.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/spec"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/engine"
)

const help = `kago — GUI regression spec runner
Usage: kago <command> [arguments]
Commands:
  run [paths]                 Run *.kago.yaml and *.kago.yml files (directories searched recursively)
  snapshot update [paths]     Run and approve captured checkpoints
  fmt [--resolved] [paths]    Print canonical specs (directories searched recursively);
                              --resolved prints each scenario's merged app and settling
                              with the defaults written out
  explain CODE                Describe a diagnostic and its fix
  version                     Print version
  help                        Show help
Run options: --parallel N (default: half the CPU count, at most 4) --keep-shots --debug-steps
             --run REGEXP (only the scenarios whose names match, as go test -run;
               one that matches none is an error)
             --report console|json|junit|gha|tap (default console)
             --artifacts-dir DIR (default .kago; every captured shot is also written to
               DIR/__screens__/<platform>-<width>x<height>/<scenario>/<shot>.png,
               the layout of approved images; a Windows or macOS display not
               at 100% adds @<scale> to the directory, such as @125 or @200)
             --metrics-out FILE (himorime-metrics/1; forces serial execution)
             --retry-failed N|stale-frame (retry any failure up to N times, or use
               stale-frame to retry only KGO1001 once. A recovery is flaky.
               Earlier traces stay in <scenario>.attempt-N.)
             --repeat N (run every scenario N times; one that both fails and passes
               is flaky)
             --allow-flaky (a flaky scenario does not fail the run)
             --display x11|wayland (Linux; default x11: XWayland under labwc;
               wayland: native Wayland under sway, approved images in linux-wayland-*)
             --block-input (Windows, elevated kago only: keep the keyboard and
               mouse from every application while scenarios run)
             On Windows and macOS kago sends real input to the desktop, so scenarios
             run one at a time; --parallel above 1 is refused, split specs over CI jobs.
Options may come before or after the paths; -- ends the options.
Exit codes: 0 passed, 1 assertion failure, 2 spec error, 3 configuration error,
            4 execution error, 5 internal error.
`

// Version is the release version. Release builds set it with
// -ldflags "-X github.com/nao1215/kago/internal/cli.Version=vX.Y.Z".
var Version = "devel"

// version returns Version when the linker set it, otherwise the module
// version the Go toolchain recorded (set by go install module@version and by
// builds in a git checkout), otherwise "devel".
func version() string {
	if Version != "devel" {
		return Version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return Version
}

// Run returns an atago-compatible exit code after executing a command. A
// failed write to out is reported on stderr as KGO5001 and makes the exit
// code 5; a failed write to stderr, which leaves no place to report it, makes
// a passing exit code 5.
func Run(ctx context.Context, args []string, out, stderr io.Writer) int {
	o, e := &output{w: out}, &output{w: stderr}
	code := dispatch(ctx, args, o, e)
	if o.err != nil && code < diag.Output.ExitCode() {
		code = emit(e, diag.Output.Errorf("write standard output: %w", o.err))
	}
	if e.err != nil && code == 0 {
		code = diag.Output.ExitCode()
	}
	return code
}

// output records the first error of the writes to w; later writes are
// skipped, so a command checks it once instead of after every write.
type output struct {
	w   io.Writer
	err error
}

// Write writes p to the underlying writer unless an earlier write failed.
func (o *output) Write(p []byte) (int, error) {
	if o.err != nil {
		return 0, o.err
	}
	n, err := o.w.Write(p)
	o.err = err
	return n, err
}

// print writes s; a failure stays in o.err.
func (o *output) print(s string) {
	_, o.err = io.WriteString(o, s)
}

// printf formats to o; a failure stays in o.err.
func (o *output) printf(format string, args ...any) {
	_, o.err = fmt.Fprintf(o, format, args...)
}

func dispatch(ctx context.Context, args []string, out, stderr *output) int {
	if len(args) == 0 {
		out.print(help)
		return 0
	}
	switch args[0] {
	case "help", "--help", "-h":
		out.print(help)
		return 0
	case "version", "--version":
		out.print("kago " + version() + "\n")
		return 0
	case "fmt":
		return format(args[1:], out, stderr)
	case "explain":
		return explain(args[1:], out, stderr)
	case "snapshot":
		if len(args) == 2 && (args[1] == "--help" || args[1] == "-h" || args[1] == "help") {
			out.print(help)
			return 0
		}
		if len(args) < 2 || args[1] != "update" {
			return emit(stderr, diag.Invocation.Errorf("usage: kago snapshot update [paths]"))
		}
		return run(ctx, "kago snapshot update", args[2:], true, out, stderr)
	case "run":
		return run(ctx, "kago run", args[1:], false, out, stderr)
	default:
		return emit(stderr, diag.Invocation.Errorf("unknown command %q", args[0]))
	}
}

// maxDefaultParallel caps the default of --parallel. Each scenario starts a
// compositor, an X server and the application, and the software Vulkan
// driver spreads each application's drawing over every CPU, so scenarios
// contend for them: on a 4-CPU CI runner, four at a time made VS Code load
// its extensions after the shot, and two at a time passed every
// third-party application.
const maxDefaultParallel = 4

// defaultParallel is the --parallel default on a machine with cpus CPUs:
// half of them, at least one and at most maxDefaultParallel.
func defaultParallel(cpus int) int { return max(1, min(cpus/2, maxDefaultParallel)) }

// selectJobs keeps the jobs whose scenario names match the --run regular
// expression; an empty one keeps every job, and one that keeps none is an
// invocation error, so a mistyped name does not pass an empty run.
func selectJobs(jobs []job, pattern string) ([]job, error) {
	if pattern == "" {
		return jobs, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, diag.Invocation.Errorf("--run: %w", err)
	}
	kept := slices.DeleteFunc(slices.Clone(jobs), func(j job) bool { return !re.MatchString(j.scenario.Name) })
	if len(kept) == 0 {
		return nil, diag.Invocation.Errorf("--run %q matches no scenario name", pattern)
	}
	return kept, nil
}

type job struct {
	suite    *spec.Spec
	scenario spec.Scenario
	// line is the scenario's line in its spec file.
	line int
}

// run executes the selected specs; with update it approves the captured
// checkpoints instead of comparing them, as kago snapshot update.
func run(ctx context.Context, command string, args []string, update bool, out, stderr *output) int {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	parallel := flags.Int("parallel", defaultParallel(runtime.NumCPU()), "isolated concurrent scenarios")
	debug := flags.Bool("debug-steps", false, "retain full before/after frames and driver routing state")
	keep := flags.Bool("keep-shots", false, "keep passing captured PNGs")
	metrics := flags.String("metrics-out", "", "write himorime metrics and force serial execution")
	artifacts := flags.String("artifacts-dir", ".kago", "trace report directory")
	report := flags.String("report", string(formatConsole), "report format written to stdout")
	display := flags.String("display", displayX11, "Linux display server: x11 or wayland")
	block := flags.Bool("block-input", false, "block the keyboard and mouse while scenarios run (Windows, elevated)")
	var p policy
	flags.Func("retry-failed", "retry any failure N times or one possible stale frame once", p.setRetries)
	allowFlaky := flags.Bool("allow-flaky", false, "pass the run when scenarios are flaky")
	flags.IntVar(&p.repeat, "repeat", 1, "run every scenario N times to find flaky ones")
	only := flags.String("run", "", "run only the scenarios whose names match this regular expression")
	paths, err := parseAnywhere(flags, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			out.print(help)
			return 0
		}
		return emit(stderr, diag.Invocation.Errorf("%w", err))
	}
	if *parallel < 1 {
		return emit(stderr, diag.Invocation.Errorf("--parallel must be positive"))
	}
	if p.retries < 0 || p.repeat < 1 {
		return emit(stderr, diag.Invocation.Errorf("--retry-failed takes a nonnegative count or stale-frame. --repeat must be at least 1"))
	}
	if p.staleOnly && p.repeat > 1 {
		return emit(stderr, diag.Invocation.Errorf("--retry-failed stale-frame cannot be combined with --repeat above 1"))
	}
	if update && (p.retries > 0 || p.repeat > 1) {
		return emit(stderr, diag.Invocation.Errorf("--retry-failed and --repeat apply to kago run; kago snapshot update approves what one run captures"))
	}
	format, err := parseFormat(*report)
	if err != nil {
		return emit(stderr, err)
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	selected, err := platformDriver(platformOptions{display: *display, displaySet: set["display"], blockInput: *block})
	if err != nil {
		return emit(stderr, err)
	}
	if *metrics != "" || selected.serial && !set["parallel"] {
		*parallel = 1
	}
	if selected.serial && *parallel > 1 {
		return emit(stderr, diag.Invocation.Errorf("--parallel %d: this driver sends real input to the one interactive desktop, so it runs one scenario at a time; run specs in parallel as separate CI jobs, such as a job matrix", *parallel))
	}
	jobs, err := loadJobs(paths, selected.display)
	if err != nil {
		return emit(stderr, diag.Ensure(err, diag.Selection))
	}
	if jobs, err = selectJobs(jobs, *only); err != nil {
		return emit(stderr, err)
	}
	dir, err := filepath.Abs(*artifacts)
	if err != nil {
		return emit(stderr, diag.Invocation.Errorf("%w", err))
	}
	if err := engine.CheckArtifacts(suites(jobs), dir); err != nil {
		return emit(stderr, diag.Ensure(err, diag.Invocation))
	}
	if *metrics != "" {
		if err := engine.CheckMetrics(*metrics); err != nil {
			return emit(stderr, diag.Output.Errorf("metrics: %w", err))
		}
	}
	// Only the console report streams markers; a machine report keeps stdout its own.
	progress := newProgress(&output{w: io.Discard})
	if format == formatConsole {
		progress = newProgress(out)
	}
	start := time.Now()
	results := execute(ctx, jobs, *parallel, selected.factory, engine.Options{Platform: selected.name, Update: update, KeepShots: *keep, DebugSteps: *debug, Artifacts: dir}, p, progress.scenario)
	elapsed := time.Since(start)
	progress.done()
	if err := engine.WriteReport(dir, results); err != nil {
		return emit(stderr, diag.Output.Errorf("%w", err))
	}
	if *metrics != "" {
		if err := engine.WriteMetrics(*metrics, results); err != nil {
			return emit(stderr, diag.Output.Errorf("metrics: %w", err))
		}
	}
	s := summary{dir: dir, elapsed: elapsed, color: progress.color, allowFlaky: *allowFlaky}
	if format == formatConsole {
		writeReport(out, jobs, results, s)
	} else if err := renderReport(out, format, jobs, results, s); err != nil {
		return emit(stderr, diag.Output.Errorf("report: %w", err))
	}
	return exitCode(results, *allowFlaky)
}

// exitCode is the exit code of a run: the largest of 1 for a failed
// scenario, or a flaky one unless allowFlaky, 4 for an errored one and 5
// for one that could not persist its output.
func exitCode(results []engine.Result, allowFlaky bool) int {
	code := 0
	for _, r := range results {
		switch statusOf(r) {
		case flaky:
			if !allowFlaky {
				code = max(code, 1)
			}
		case failed:
			code = max(code, 1)
		case errored:
			code = max(code, diag.Execution.ExitCode())
			if r.Output {
				code = diag.Output.ExitCode()
			}
		case passed:
		}
	}
	return code
}

// execute runs the jobs on parallel workers and calls finished with each
// result as its scenario ends, in completion order.
func execute(ctx context.Context, jobs []job, parallel int, factory driver.Factory, options engine.Options, p policy, finished func(engine.Result)) []engine.Result {
	results := make([]engine.Result, len(jobs))
	queue := make(chan int)
	var workers sync.WaitGroup
	for range min(parallel, len(jobs)) {
		workers.Go(func() {
			for i := range queue {
				j := jobs[i]
				results[i] = runScenario(ctx, j, factory, options, p)
				finished(results[i])
			}
		})
	}
	for i := range jobs {
		queue <- i
	}
	close(queue)
	workers.Wait()
	return results
}

// suites returns the specs of jobs, each once, in job order.
func suites(jobs []job) []*spec.Spec {
	var out []*spec.Spec
	for _, j := range jobs {
		if !slices.Contains(out, j.suite) {
			out = append(out, j.suite)
		}
	}
	return out
}

// loadJobs loads every selected spec, with its coordinate expressions
// evaluated for display, before any scenario runs.
func loadJobs(paths []string, display gui.Display) ([]job, error) {
	files, err := specTargets(paths)
	if err != nil {
		return nil, err
	}
	specs := make([]*spec.Spec, 0, len(files))
	lines := make([][]int, 0, len(files))
	for _, path := range files {
		suite, located, err := spec.LoadLines(path, display)
		if err != nil {
			return nil, err
		}
		specs = append(specs, suite)
		lines = append(lines, located)
	}
	if err := engine.CheckRun(specs); err != nil {
		return nil, err
	}
	var jobs []job
	for i, suite := range specs {
		for k, s := range suite.Scenarios {
			jobs = append(jobs, job{suite, s, lines[i][k]})
		}
	}
	return jobs, nil
}

// collectSpecFiles resolves targets the way atago does: a file is taken as
// given, a directory is searched recursively with no directory skipped, a
// trailing "..." is tolerated, and the result keeps the given order without duplicates.
func collectSpecFiles(targets []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, t := range targets {
		t = strings.TrimSuffix(t, "...")
		t = strings.TrimSuffix(t, string(os.PathSeparator))
		if t == "" {
			t = "."
		}
		info, err := os.Stat(t)
		if err != nil {
			return nil, fmt.Errorf("cannot access %q: %w", t, statReason(err))
		}
		if !info.IsDir() {
			add(filepath.Clean(t))
			continue
		}
		if err := walkSpecDir(t, add); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// walkSpecDir collects every spec file under dir. The separator after dir
// makes the walk enter a dir that is a symbolic link; without it WalkDir
// takes the link for a file and finds nothing.
func walkSpecDir(dir string, add func(string)) error {
	return filepath.WalkDir(dir+string(filepath.Separator), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("cannot search %q for spec files: %w", dir, err)
		}
		if !d.IsDir() && isSpecFile(path) {
			add(filepath.Clean(path))
		}
		return nil
	})
}

func isSpecFile(p string) bool {
	return strings.HasSuffix(p, ".kago.yaml") || strings.HasSuffix(p, ".kago.yml")
}

// statReason drops the path and syscall prefix that the message already names.
func statReason(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// specTargets defaults to the current directory and refuses an empty selection.
func specTargets(targets []string) ([]string, error) {
	if len(targets) == 0 {
		targets = []string{"."}
	}
	files, err := collectSpecFiles(targets)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		quoted := make([]string, len(targets))
		for i, t := range targets {
			quoted[i] = strconv.Quote(t)
		}
		return nil, fmt.Errorf("no *.kago.yaml (or *.kago.yml) files found in %s", strings.Join(quoted, ", "))
	}
	return files, nil
}

// platformOptions are the run options that select and configure a driver.
type platformOptions struct {
	// display is --display; displaySet reports that the command line gave it.
	display    string
	displaySet bool
	// blockInput is --block-input.
	blockInput bool
}

// platform is the driver a run uses.
type platform struct {
	// name is the baseline namespace of the driver's approved images.
	name    string
	factory driver.Factory
	// serial reports a driver that drives one shared desktop, one scenario at a time.
	serial bool
	// display is the key of the driver's values in a spec's vars.
	display gui.Display
}

// The --display values: the Linux display server a run drives.
const (
	displayX11     = "x11"
	displayWayland = "wayland"
)

// emit writes err to w and returns its exit code; an error without a
// diagnostic is an internal error.
func emit(w *output, err error) int {
	err = diag.Ensure(err, diag.Internal)
	w.printf("%v\n", err)
	code, ok := diag.Of(err)
	if !ok {
		return diag.Internal.ExitCode()
	}
	return code.ExitCode()
}
