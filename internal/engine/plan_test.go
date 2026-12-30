package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/spec"
)

func TestCheckRun(t *testing.T) {
	parse := func(path, source string) *spec.Spec {
		suite, err := spec.Parse(path, []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		return suite
	}
	one := parse("one.kago.yaml", minimalSpec)
	measured := parse("measured.kago.yaml", strings.Replace(minimalSpec, "- shot: initial", "- {key: x, record: op}", 1))
	if err := CheckRun([]*spec.Spec{one}); err != nil {
		t.Fatal(err)
	}
	for want, specs := range map[string][]*spec.Spec{
		"two.kago.yaml:1: scenario names must be unique across this run: test": {one, parse("two.kago.yaml", minimalSpec)},
		`other.kago.yaml:1: duplicate metric name "test.`:                      {measured, parse("other.kago.yaml", strings.Replace(strings.Replace(minimalSpec, "name: test", "name: Test", 1), "- shot: initial", "- {key: x, record: op}", 1))},
	} {
		err := CheckRun(specs)
		if code, _ := diag.Of(err); code != diag.Spec || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q, got %v", want, err)
		}
	}
}

// TestCheckRunUnsetEnvironment fails a run before any scenario when a guarded
// field references an unset variable, a shell command's ${env:NAME} included,
// and leaves a shell command's own ${NAME} to the shell.
func TestCheckRunUnsetEnvironment(t *testing.T) {
	for patch, want := range map[string]bool{
		"command: 'app ${env:KAGO_TEST_UNSET_RUN}'":              true,
		"command: app, cwd: '${env:KAGO_TEST_UNSET_RUN}'":        true,
		"command: 'app ${env:KAGO_TEST_UNSET_RUN}', shell: true": true,
		"command: 'app $${env:KAGO_TEST_UNSET_RUN}'":             false,
		"command: 'app ${KAGO_TEST_UNSET_RUN}', shell: true":     false,
	} {
		suite, err := spec.Parse("env.kago.yaml", []byte(strings.Replace(minimalSpec, "command: app", patch, 1)))
		if err != nil {
			t.Fatal(err)
		}
		err = CheckRun([]*spec.Spec{suite})
		if code, _ := diag.Of(err); (code == diag.UnsetEnvironment) != want {
			t.Errorf("%s: %v", patch, err)
		}
	}
	suite, err := spec.Parse("env.kago.yaml", []byte(strings.Replace(minimalSpec, "shot: initial", "type: '${env:KAGO_TEST_UNSET_RUN}'", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := diag.Of(CheckRun([]*spec.Spec{suite})); code != diag.UnsetEnvironment {
		t.Fatal("type step with an unset variable accepted")
	}
	for _, exec := range []string{"'touch ${env:KAGO_TEST_UNSET_RUN}'", "{command: 'touch ${env:KAGO_TEST_UNSET_RUN}', shell: true}"} {
		suite, err := spec.Parse("env.kago.yaml", []byte(strings.Replace(minimalSpec, "shot: initial", "exec: "+exec, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if code, _ := diag.Of(CheckRun([]*spec.Spec{suite})); code != diag.UnsetEnvironment {
			t.Errorf("exec: %s with an unset variable accepted", exec)
		}
	}
}

// TestCheckDirectories rejects a scenario name that two spec files of one
// directory define, whether or not the run selected both files, because they
// share the approved images under __screens__/<platform>/<scenario>.
func TestCheckDirectories(t *testing.T) {
	dir := t.TempDir()
	write := func(name, source string) string {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	login := write("login.kago.yaml", "version: '1'\napp: {command: app, size: [8, 8]}\nscenarios:\n  - name: smoke\n    steps: [{shot: initial}]\n")
	write("nested/other.kago.yaml", "version: '1'\napp: {command: app, size: [8, 8]}\nscenarios: [{name: smoke, steps: [{shot: initial}]}]\n")
	write("broken.kago.yaml", "version: [")
	write("notes.yaml", "scenarios: [{name: smoke}]\n")
	if err := checkDirectories([]string{login}); err != nil {
		t.Fatal("a nested, broken or unrelated file counted as a sibling:", err)
	}
	write("settings.kago.yml", "version: '1'\napp: {command: app, size: [8, 8]}\nscenarios:\n  - name: other\n    steps: [{shot: initial}]\n  - {name: smoke, steps: [{shot: initial}]}\n")
	err := checkDirectories([]string{login})
	want := fmt.Sprintf("%s:6: scenario smoke is also defined at %s:4;", filepath.Join(dir, "settings.kago.yml"), login)
	if code, _ := diag.Of(err); code != diag.Spec || !strings.Contains(err.Error(), want) {
		t.Fatalf("want %q, got %v", want, err)
	}
}

// TestCheckArtifacts rejects an artifacts directory whose writes would land
// among a spec's approved images: the spec directory itself, a symbolic link
// to it, a directory inside __screens__, and a scenario trace directory that
// links into __screens__. A separate directory passes.
func TestCheckArtifacts(t *testing.T) {
	dir := t.TempDir()
	specDir := filepath.Join(dir, "specs")
	if err := os.MkdirAll(filepath.Join(specDir, "__screens__", "test-8x8", "test"), 0700); err != nil {
		t.Fatal(err)
	}
	suite, err := spec.Parse(filepath.Join(specDir, "case.kago.yaml"), []byte(minimalSpec))
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(specDir, link); err != nil {
		t.Fatal(err)
	}
	traced := filepath.Join(dir, "traced")
	if err := os.MkdirAll(traced, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(specDir, "__screens__", "test-8x8", "test"), filepath.Join(traced, "test")); err != nil {
		t.Fatal(err)
	}
	for _, artifacts := range []string{specDir, link, filepath.Join(link, "__screens__", "test-8x8"), filepath.Join(specDir, "__screens__", "missing", "deeper"), traced} {
		err := CheckArtifacts([]*spec.Spec{suite}, artifacts)
		if code, _ := diag.Of(err); code != diag.Invocation || !strings.Contains(err.Error(), "approved images") {
			t.Errorf("%s: %v", artifacts, err)
		}
	}
	for _, artifacts := range []string{filepath.Join(dir, ".kago"), filepath.Join(specDir, ".kago"), dir} {
		if err := CheckArtifacts([]*spec.Spec{suite}, artifacts); err != nil {
			t.Errorf("%s: %v", artifacts, err)
		}
	}
}

// TestCheckDirectoriesDecodesNamesAsSpecsDo finds a collision through a
// scenario name written as a block scalar, which the spec decoder accepts,
// and through an explicitly selected spec file of another extension.
func TestCheckDirectoriesDecodesNamesAsSpecsDo(t *testing.T) {
	write := func(dir, name, source string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	block := "version: '1'\napp: {command: app, size: [8, 8]}\nscenarios:\n  - name: |-\n      smoke\n    steps: [{shot: initial}]\n"
	plain := "version: '1'\napp: {command: app, size: [8, 8]}\nscenarios: [{name: smoke, steps: [{shot: initial}]}]\n"
	if _, err := spec.Parse("block.kago.yaml", []byte(block)); err != nil {
		t.Fatal("the block scalar name is not a valid spec:", err)
	}
	dir := t.TempDir()
	login := write(dir, "login.kago.yaml", plain)
	write(dir, "settings.kago.yaml", block)
	if code, _ := diag.Of(checkDirectories([]string{login})); code != diag.Spec {
		t.Fatal("a block scalar scenario name escaped the collision check")
	}
	dir = t.TempDir()
	write(dir, "login.kago.yaml", plain)
	custom := write(dir, "custom.yaml", plain)
	err := checkDirectories([]string{custom})
	if code, _ := diag.Of(err); code != diag.Spec || !strings.Contains(err.Error(), "custom.yaml") {
		t.Fatalf("an explicitly selected spec file escaped the collision check: %v", err)
	}
}

// TestDirectoriesNamedLikePatterns reads a spec directory whose name holds
// the characters of a file name pattern, such as a web framework's [id]
// route: sibling specs and extra approved images are found there, and an
// unclosed bracket fails nothing.
func TestDirectoriesNamedLikePatterns(t *testing.T) {
	for _, name := range []string{"[id]", "wip[", "a*b"} {
		dir := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			continue // Windows has no such name.
		}
		selected := filepath.Join(dir, "one.kago.yaml")
		for _, path := range []string{selected, filepath.Join(dir, "two.kago.yaml")} {
			if err := os.WriteFile(path, []byte(minimalSpec), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := checkDirectories([]string{selected}); err == nil || !strings.Contains(err.Error(), "is also defined at") {
			t.Errorf("%s: sibling collision: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "stale.png"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		images := newApprovedImages(dir, "", false)
		if err := images.extra(); err == nil || !strings.Contains(err.Error(), "extra baseline: "+filepath.Join(dir, "stale.png")) {
			t.Errorf("%s: extra baseline: %v", name, err)
		}
	}
}
