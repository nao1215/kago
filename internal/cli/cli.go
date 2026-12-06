// Package cli wires the engine to the selected platform driver.
package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver/linux"
	"github.com/nao1215/kago/internal/engine"
)

const help = `kago — GUI regression spec runner
Usage: kago <command> [arguments]
Commands:
  run [paths]                 Run *.kago.yaml files (directories searched recursively)
  snapshot update [paths]     Approve captured checkpoints
  fmt [paths]                Print canonical specs
  explain CODE               Describe a diagnostic and its fix
  version                    Print version
  help                       Show help
Run options: --parallel N --update-snapshots --keep-shots --debug-steps --artifacts-dir DIR
             --metrics-out FILE (himorime-metrics/1; forces serial execution)
Exit codes: 0 passed, 1 assertion failure, 2 spec error, 3 configuration error,
            4 execution error, 5 internal error.
`

// Run returns an atago-compatible exit code after executing a command.
func Run(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = io.WriteString(out, help)
		return 0
	}
	switch args[0] {
	case "help", "--help", "-h":
		_, _ = io.WriteString(out, help)
		return 0
	case "version", "--version":
		_, _ = io.WriteString(out, "kago devel\n")
		return 0
	case "fmt":
		return format(args[1:], out, stderr)
	case "explain":
		return explain(args[1:], out, stderr)
	case "snapshot":
		if len(args) < 2 || args[1] != "update" {
			return emit(stderr, diag.Invocation.Errorf("usage: kago snapshot update [paths]"))
		}
		return run(ctx, append([]string{"--update-snapshots"}, args[2:]...), out, stderr)
	case "run":
		return run(ctx, args[1:], out, stderr)
	default:
		return emit(stderr, diag.Invocation.Errorf("unknown command %q", args[0]))
	}
}

type job struct {
	spec     *engine.Spec
	scenario engine.Scenario
}

func run(ctx context.Context, args []string, out, stderr io.Writer) int {
	flags := flag.NewFlagSet("kago run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	parallel := flags.Int("parallel", runtime.NumCPU(), "isolated concurrent scenarios")
	update := flags.Bool("update-snapshots", false, "approve captured checkpoints")
	debug := flags.Bool("debug-steps", false, "retain full before/after frames and driver routing state")
	keep := flags.Bool("keep-shots", false, "keep passing captured PNGs")
	metrics := flags.String("metrics-out", "", "write himorime metrics and force serial execution")
	artifacts := flags.String("artifacts-dir", ".kago", "trace report directory")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			_, _ = io.WriteString(out, help)
			return 0
		}
		return emit(stderr, diag.Invocation.Errorf("%w", err))
	}
	if *parallel < 1 {
		return emit(stderr, diag.Invocation.Errorf("parallel must be positive"))
	}
	paths := flags.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}
	jobs, err := loadJobs(paths)
	if err != nil {
		return emit(stderr, diag.Ensure(err, diag.Selection))
	}
	dir, err := filepath.Abs(*artifacts)
	if err != nil {
		return emit(stderr, diag.Invocation.Errorf("%w", err))
	}
	if *metrics != "" {
		*parallel = 1
	}
	results := execute(ctx, jobs, *parallel, engine.Options{Platform: "linux-x11", Update: *update, KeepShots: *keep, DebugSteps: *debug, Artifacts: dir})
	if err := engine.WriteReport(dir, results); err != nil {
		return emit(stderr, diag.Output.Errorf("%w", err))
	}
	if *metrics != "" {
		if err := engine.WriteMetrics(*metrics, results); err != nil {
			return emit(stderr, diag.Output.Errorf("metrics: %w", err))
		}
	}
	code := 0
	for _, r := range results {
		status := "PASS"
		if r.Error != "" {
			status = "FAIL"
			code = max(code, 1)
			if r.Execution {
				code = 4
			}
		}
		_, _ = fmt.Fprintf(out, "%s %s (%s) %s\n", status, r.Name, r.Duration, r.Error)
	}
	_, _ = fmt.Fprintf(out, "Trace: %s\n", filepath.Join(dir, "report.html"))
	return code
}
func execute(ctx context.Context, jobs []job, parallel int, options engine.Options) []engine.Result {
	results := make([]engine.Result, len(jobs))
	queue := make(chan int)
	var workers sync.WaitGroup
	for range min(parallel, len(jobs)) {
		workers.Go(func() {
			for i := range queue {
				j := jobs[i]
				results[i] = engine.Run(ctx, j.spec, j.scenario, linux.New, options)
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
func loadJobs(paths []string) ([]job, error) {
	files, err := discover(paths)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no *.kago.yaml files found")
	}
	var jobs []job
	names := map[string]bool{}
	metrics := map[string]bool{}
	for _, path := range files {
		spec, err := engine.Load(path)
		if err != nil {
			return nil, err
		}
		for _, s := range spec.Scenarios {
			if names[s.Name] {
				return nil, diag.Spec.Errorf("%s:1: scenario names must be unique across this run: %s", path, s.Name)
			}
			names[s.Name] = true
			identifiers, err := engine.MetricNames(s)
			if err != nil {
				return nil, diag.Spec.Errorf("%s:1: %w", path, err)
			}
			for _, name := range identifiers {
				if metrics[name] {
					return nil, diag.Spec.Errorf("%s:1: duplicate metric name %q", path, name)
				}
				metrics[name] = true
			}
			jobs = append(jobs, job{spec, s})
		}
	}
	return jobs, nil
}
func discover(paths []string) ([]string, error) {
	found := map[string]bool{}
	for _, path := range paths {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		err = filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path != abs && (strings.HasPrefix(d.Name(), ".") || d.Name() == "__screens__" || d.Name() == "bin" || d.Name() == "plan") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, ".kago.yaml") {
				found[path] = true
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	files := make([]string, 0, len(found))
	for file := range found {
		files = append(files, file)
	}
	sort.Strings(files)
	return files, nil
}

func emit(w io.Writer, err error) int {
	err = diag.Ensure(err, diag.Internal)
	code, _ := diag.Of(err)
	_, _ = fmt.Fprintln(w, err)
	return code.ExitCode()
}
func explain(args []string, out, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, _ = io.WriteString(out, help)
		return 0
	}
	if len(args) == 0 {
		for _, entry := range diag.All() {
			_, _ = fmt.Fprintf(out, "%s %s\n", entry.Code, entry.Summary)
		}
		return 0
	}
	if len(args) != 1 {
		return emit(stderr, diag.Invocation.Errorf("usage: kago explain CODE"))
	}
	entry, ok := diag.Lookup(args[0])
	if !ok {
		return emit(stderr, diag.Invocation.Errorf("unknown diagnostic %q", args[0]))
	}
	_, _ = fmt.Fprintf(out, "%s: %s\n\n%s\n\nFix: %s\n", entry.Code, entry.Summary, entry.Detail, entry.Fix)
	return 0
}

func format(args []string, out, stderr io.Writer) int {
	if len(args) == 0 {
		return emit(stderr, diag.Invocation.Errorf("usage: kago fmt [paths]"))
	}
	for _, path := range args {
		spec, err := engine.Load(path)
		if err != nil {
			return emit(stderr, diag.Ensure(err, diag.Selection))
		}
		data, err := engine.Format(spec)
		if err != nil {
			return emit(stderr, diag.Output.Errorf("%w", err))
		}
		if _, err := out.Write(data); err != nil {
			return emit(stderr, diag.Output.Errorf("%w", err))
		}
	}
	return 0
}
