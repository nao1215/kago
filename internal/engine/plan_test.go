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
	measured := parse("measured.kago.yaml", strings.Replace(minimalSpec, "- shot: initial", "- {key: x, measure: op}", 1))
	if err := CheckRun([]*spec.Spec{one}); err != nil {
		t.Fatal(err)
	}
	for want, specs := range map[string][]*spec.Spec{
		"two.kago.yaml:1: scenario names must be unique across this run: test": {one, parse("two.kago.yaml", minimalSpec)},
		`other.kago.yaml:1: duplicate metric name "test.`:                      {measured, parse("other.kago.yaml", strings.Replace(strings.Replace(minimalSpec, "name: test", "name: Test", 1), "- shot: initial", "- {key: x, measure: op}", 1))},
	} {
		err := CheckRun(specs)
		if code, _ := diag.Of(err); code != diag.Spec || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q, got %v", want, err)
		}
	}
}

// TestCheckRunUnsetEnvironment fails a run before any scenario when a guarded
// field references an unset variable, and leaves shell commands to the shell.
func TestCheckRunUnsetEnvironment(t *testing.T) {
	for patch, want := range map[string]bool{
		"command: 'app ${env:KAGO_TEST_UNSET_RUN}'":              true,
		"command: app, cwd: '${env:KAGO_TEST_UNSET_RUN}'":        true,
		"command: 'app ${env:KAGO_TEST_UNSET_RUN}', shell: true": false,
		"command: 'app $${env:KAGO_TEST_UNSET_RUN}'":             false,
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
