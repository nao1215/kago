// Package run decides what one kago run executes and how: it finds and
// loads the specs, checks them as a whole before any scenario starts,
// selects the scenarios, and runs them on parallel workers with retries and
// repeats. The engine runs each scenario; the command line parses the
// arguments and prints the results.
package run

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nao1215/kago/internal/artifact"
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/spec"
)

// selectJobs keeps the jobs whose scenario names match the --run regular
// expression; an empty one keeps every job, and one that keeps none is an
// invocation error, so a mistyped name does not pass an empty run.
func selectJobs(jobs []Job, pattern string) ([]Job, error) {
	if pattern == "" {
		return jobs, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, diag.Invocation.Errorf("--run: %w", err)
	}
	kept := slices.DeleteFunc(slices.Clone(jobs), func(j Job) bool { return !re.MatchString(j.scenario.Name) })
	if len(kept) == 0 {
		return nil, diag.Invocation.Errorf("--run %q matches no scenario name", pattern)
	}
	return kept, nil
}

// Job is one scenario of a loaded spec.
type Job struct {
	// Suite is the spec the scenario belongs to.
	Suite *spec.Spec
	// scenario is the scenario to run.
	scenario spec.Scenario
	// Line is the scenario's line in its spec file.
	Line int
}

// suites returns the specs of jobs, each once, in job order.
func suites(jobs []Job) []*spec.Spec {
	var out []*spec.Spec
	for _, j := range jobs {
		if !slices.Contains(out, j.Suite) {
			out = append(out, j.Suite)
		}
	}
	return out
}

// Load loads every selected spec, with its coordinate expressions
// evaluated for display, before any scenario runs, and keeps the scenarios
// whose names match pattern, the --run regular expression.
func Load(paths []string, display gui.Display, pattern string) ([]Job, error) {
	files, err := Files(paths)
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
	if err := checkRun(specs); err != nil {
		return nil, err
	}
	var jobs []Job
	for i, suite := range specs {
		for k, s := range suite.Scenarios {
			jobs = append(jobs, Job{suite, s, lines[i][k]})
		}
	}
	return selectJobs(jobs, pattern)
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
	return artifact.IsSpec(p)
}

// statReason drops the path and syscall prefix that the message already names.
func statReason(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// Files defaults to the current directory and refuses an empty selection.
func Files(targets []string) ([]string, error) {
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
