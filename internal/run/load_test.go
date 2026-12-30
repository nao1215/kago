package run

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/spec"
)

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
	if _, err := Files([]string{empty}); err == nil || err.Error() != fmt.Sprintf("no *.kago.yaml (or *.kago.yml) files found in %q", empty) {
		t.Fatal(err)
	}
	if _, err := Load([]string{dir}, "", ""); err == nil {
		t.Fatal("invalid spec accepted")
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
	if _, err := Load([]string{path}, "", ""); err == nil {
		t.Fatal("normalized collision accepted")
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
	_, err := Load([]string{filepath.Join(dir, "login.kago.yaml")}, "", "")
	if err == nil || !strings.Contains(err.Error(), "settings.kago.yaml:3: scenario smoke is also defined at "+filepath.Join(dir, "login.kago.yaml")+":3") {
		t.Fatal(err)
	}
}

// TestSelectJobs keeps the scenarios --run matches, keeps all without it, and
// refuses a pattern that matches none or does not compile.
func TestSelectJobs(t *testing.T) {
	var jobs []Job
	for _, name := range []string{"save", "save-as", "menu", "drag"} {
		jobs = append(jobs, Job{scenario: spec.Scenario{Name: name}})
	}
	names := func(js []Job) []string {
		var out []string
		for _, j := range js {
			out = append(out, j.scenario.Name)
		}
		return out
	}
	for pattern, want := range map[string][]string{
		"":         {"save", "save-as", "menu", "drag"},
		"save":     {"save", "save-as"},
		"^save$":   {"save"},
		"menu|^dr": {"menu", "drag"},
	} {
		got, err := selectJobs(jobs, pattern)
		if err != nil || !slices.Equal(names(got), want) {
			t.Errorf("--run %q kept %q, %v; want %q", pattern, names(got), err, want)
		}
	}
	if len(jobs) != 4 {
		t.Fatal("selectJobs changed its input")
	}
	for pattern, text := range map[string]string{"^nothing$": "matches no scenario name", "(": "--run: error parsing regexp"} {
		if _, err := selectJobs(jobs, pattern); err == nil || !strings.Contains(err.Error(), text) || !strings.Contains(err.Error(), "KGO3") {
			t.Errorf("--run %q: %v", pattern, err)
		}
	}
}

// TestDiscoveryFollowsALinkedDirectory searches a directory given through a
// symbolic link, as a file given through one is run.
func TestDiscoveryFollowsALinkedDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "specs", "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "specs", "nested", "a.kago.yaml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "specs"), link); err != nil {
		t.Skip("symbolic links are unavailable:", err)
	}
	want := []string{filepath.Join(link, "nested", "a.kago.yaml")}
	if got, err := collectSpecFiles([]string{link}); err != nil || !slices.Equal(got, want) {
		t.Fatalf("collectSpecFiles = %q, %v, want %q", got, err, want)
	}
}
