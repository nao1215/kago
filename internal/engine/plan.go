package engine

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/spec"
)

// scenarioLayout places the files of one scenario run: approved images beside
// the spec under __screens__/<platform>-<width>x<height>[@<scale>]/<scenario>, captured
// images in the same layout under the artifacts directory, and the trace under
// <artifacts>/<scenario>. The scenario name alone keys every path, which is
// why CheckRun rejects a name that repeats in a run or in a spec directory.
func scenarioLayout(specPath, artifacts, platform string, scale driver.Scale, size []int, scenario string) (baselines, screens, trace string) {
	shots := filepath.Join("__screens__", fmt.Sprintf("%s-%dx%d%s", platform, size[0], size[1], scale.Suffix()), scenario)
	return filepath.Join(filepath.Dir(specPath), shots), filepath.Join(artifacts, shots), filepath.Join(artifacts, scenario)
}

// CheckArtifacts rejects an artifacts directory whose writes land among the
// approved images of a spec: the artifacts directory, its __screens__ copy or
// a scenario's trace directory resolving to the spec directory's __screens__
// or a directory inside it, through symbolic links too. Captures written
// there would replace approved images, or create missing ones, in a run that
// does not approve, and then compare equal to themselves. It runs before any
// scenario writes.
func CheckArtifacts(specs []*spec.Spec, artifacts string) error {
	artifacts, err := filepath.Abs(artifacts)
	if err != nil {
		return err
	}
	for _, suite := range specs {
		dir, err := filepath.Abs(filepath.Dir(suite.Path))
		if err != nil {
			return err
		}
		approved := resolvedPath(filepath.Join(dir, "__screens__"))
		targets := []string{artifacts, filepath.Join(artifacts, "__screens__")}
		for _, s := range suite.Scenarios {
			targets = append(targets, filepath.Join(artifacts, s.Name))
		}
		for _, target := range targets {
			if rel, err := filepath.Rel(approved, resolvedPath(target)); err == nil && filepath.IsLocal(rel) {
				return diag.Invocation.Errorf("--artifacts-dir %s: kago would write %s among the approved images of %s under %s; choose a directory outside %s", artifacts, target, suite.Path, approved, approved)
			}
		}
	}
	return nil
}

// resolvedPath returns path with the symbolic links of its longest existing
// prefix resolved, so two spellings of one directory compare equal before it
// exists.
func resolvedPath(path string) string {
	var missing []string
	for {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			return filepath.Join(append([]string{real}, missing...)...)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return filepath.Join(append([]string{path}, missing...)...)
		}
		missing = append([]string{filepath.Base(path)}, missing...)
		path = parent
	}
}

// CheckRun rejects guarded ${env:NAME} references to unset variables, and
// scenario names and metric names that repeat across the specs of one run or
// among the spec files of one directory: the layout keys every artifact and
// approved image by the scenario name alone, and the metrics output keys every
// metric by its name.
func CheckRun(specs []*spec.Spec) error {
	paths := make([]string, len(specs))
	for i, s := range specs {
		paths[i] = s.Path
	}
	if err := checkDirectories(paths); err != nil {
		return err
	}
	names := map[string]bool{}
	metrics := map[string]bool{}
	for _, suite := range specs {
		for _, s := range suite.Scenarios {
			if err := suite.CheckEnvironment(s); err != nil {
				return diag.UnsetEnvironment.Errorf("%s: %s: %w", suite.Path, s.Name, err)
			}
			if names[s.Name] {
				return diag.Spec.Errorf("%s:1: scenario names must be unique across this run: %s", suite.Path, s.Name)
			}
			names[s.Name] = true
			identifiers, err := spec.MetricNames(s)
			if err != nil {
				return diag.Spec.Errorf("%s:1: %w", suite.Path, err)
			}
			for _, name := range identifiers {
				if metrics[name] {
					return diag.Spec.Errorf("%s:1: duplicate metric name %q", suite.Path, name)
				}
				metrics[name] = true
			}
		}
	}
	return nil
}

// checkDirectories rejects a scenario name defined by two spec files of one
// directory, for every directory that holds one of paths. The spec files of a
// directory share the approved images under __screens__/<platform>/<scenario>
// (see scenarioLayout), so such scenarios would compare with, overwrite and
// prune each other's images. Every *.kago.yaml and *.kago.yml file of the
// directory counts, selected for the run or not, and so does every selected
// file of another name; a file that is not YAML is left to its own run.
func checkDirectories(paths []string) error {
	var dirs []string
	for _, path := range paths {
		if dir := filepath.Dir(path); !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	for _, dir := range dirs {
		var files []string
		for _, pattern := range []string{"*.kago.yaml", "*.kago.yml"} {
			matches, err := filepath.Glob(filepath.Join(dir, pattern))
			if err != nil {
				return err
			}
			files = append(files, matches...)
		}
		for _, path := range paths {
			if filepath.Dir(path) == dir && !slices.Contains(files, filepath.Join(dir, filepath.Base(path))) {
				files = append(files, filepath.Join(dir, filepath.Base(path)))
			}
		}
		slices.Sort(files)
		defined := map[string]string{}
		for _, file := range files {
			// A sibling that cannot be read, such as a FIFO, is left to its own run.
			data, err := readRegular(file, unbounded)
			if err != nil {
				continue
			}
			for _, s := range spec.ScenarioNames(data) {
				if first, ok := defined[s.Name]; ok {
					return diag.Spec.Errorf("%s:%d: scenario %s is also defined at %s; spec files in one directory share the approved images under __screens__/<platform>/<scenario>, so rename one of the scenarios", file, s.Line, s.Name, first)
				}
				defined[s.Name] = fmt.Sprintf("%s:%d", file, s.Line)
			}
		}
	}
	return nil
}
