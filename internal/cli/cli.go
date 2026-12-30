// Package cli wires the engine to the selected platform driver.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/nao1215/kago/internal/driver/platform"
	"github.com/nao1215/kago/internal/report"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/run"

	"github.com/nao1215/kago/internal/diag"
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
		return runSpecs(ctx, "kago snapshot update", args[2:], true, out, stderr)
	case "run":
		return runSpecs(ctx, "kago run", args[1:], false, out, stderr)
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

// checkPolicy rejects --retry-failed and --repeat values that cannot run
// together, or with kago snapshot update.
func checkPolicy(p run.Policy, update bool) error {
	if p.Retries < 0 || p.Repeat < 1 {
		return diag.Invocation.Errorf("--retry-failed takes a nonnegative count or stale-frame. --repeat must be at least 1")
	}
	if p.StaleOnly && p.Repeat > 1 {
		return diag.Invocation.Errorf("--retry-failed stale-frame cannot be combined with --repeat above 1")
	}
	if update && (p.Retries > 0 || p.Repeat > 1) {
		return diag.Invocation.Errorf("--retry-failed and --repeat apply to kago run; kago snapshot update approves what one run captures")
	}
	return nil
}

// runSpecs executes the selected specs; with update it approves the captured
// checkpoints instead of comparing them, as kago snapshot update.
func runSpecs(ctx context.Context, command string, args []string, update bool, out, stderr *output) int {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	parallel := flags.Int("parallel", defaultParallel(runtime.NumCPU()), "isolated concurrent scenarios")
	debug := flags.Bool("debug-steps", false, "retain full before/after frames and driver routing state")
	keep := flags.Bool("keep-shots", false, "keep passing captured PNGs")
	metrics := flags.String("metrics-out", "", "write himorime metrics and force serial execution")
	artifacts := flags.String("artifacts-dir", ".kago", "trace report directory")
	reportFlag := flags.String("report", string(formatConsole), "report format written to stdout")
	display := flags.String("display", platform.DisplayX11, "Linux display server: x11 or wayland")
	block := flags.Bool("block-input", false, "block the keyboard and mouse while scenarios run (Windows, elevated)")
	var p run.Policy
	flags.Func("retry-failed", "retry any failure N times or one possible stale frame once", p.SetRetries)
	allowFlaky := flags.Bool("allow-flaky", false, "pass the run when scenarios are flaky")
	flags.IntVar(&p.Repeat, "repeat", 1, "run every scenario N times to find flaky ones")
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
	if err := checkPolicy(p, update); err != nil {
		return emit(stderr, err)
	}
	format, err := parseFormat(*reportFlag)
	if err != nil {
		return emit(stderr, err)
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	selected, err := platform.Select(platform.Options{Display: *display, DisplaySet: set["display"], BlockInput: *block})
	if err != nil {
		return emit(stderr, err)
	}
	if *parallel, err = parallelism(selected, *parallel, set["parallel"], *metrics != ""); err != nil {
		return emit(stderr, err)
	}
	jobs, err := run.Load(paths, selected.Display)
	if err != nil {
		return emit(stderr, diag.Ensure(err, diag.Selection))
	}
	if jobs, err = run.Select(jobs, *only); err != nil {
		return emit(stderr, err)
	}
	dir, err := filepath.Abs(*artifacts)
	if err != nil {
		return emit(stderr, diag.Invocation.Errorf("%w", err))
	}
	if err := run.CheckArtifacts(jobs, dir); err != nil {
		return emit(stderr, diag.Ensure(err, diag.Invocation))
	}
	if *metrics != "" {
		if err := report.CheckMetrics(*metrics); err != nil {
			return emit(stderr, diag.Output.Errorf("metrics: %w", err))
		}
	}
	// Only the console report streams markers; a machine report keeps stdout its own.
	progress := newProgress(&output{w: io.Discard})
	if format == formatConsole {
		progress = newProgress(out)
	}
	start := time.Now()
	results := run.Execute(ctx, jobs, *parallel, selected.Factory, engine.Options{Platform: selected.Name, Update: update, KeepShots: *keep, DebugSteps: *debug, Artifacts: dir}, p, progress.scenario)
	elapsed := time.Since(start)
	progress.done()
	if err := report.Write(dir, results); err != nil {
		return emit(stderr, diag.Output.Errorf("%w", err))
	}
	if *metrics != "" {
		if err := report.WriteMetrics(*metrics, results); err != nil {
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
func exitCode(results []result.Result, allowFlaky bool) int {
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

// parallelism returns how many scenarios a run starts at once: parallel,
// or 1 when metrics are written or a serial driver runs without --parallel.
// A serial driver refuses more than one.
func parallelism(selected platform.Selected, parallel int, given, metrics bool) (int, error) {
	if metrics || selected.Serial && !given {
		parallel = 1
	}
	if selected.Serial && parallel > 1 {
		return 0, diag.Invocation.Errorf("--parallel %d: this driver sends real input to the one interactive desktop, so it runs one scenario at a time; run specs in parallel as separate CI jobs, such as a job matrix", parallel)
	}
	return parallel, nil
}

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
