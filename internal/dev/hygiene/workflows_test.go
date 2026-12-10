package hygiene

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestGUIWorkflows(t *testing.T) { rule(t, "K040") }

func TestGUIWorkflowsGuard(t *testing.T) {
	const coverage = "run: |\n  for workflow in gui.yml ci.yml; do\n    echo\n  done\n"
	const good = "on:\n  schedule:\n    - cron: \"0 5 * * 1\"\njobs:\n  run:\n    steps:\n      - run: make build-cover\n      - run: bin/kago run e2e\n"
	workflows := func(gui string) fstest.MapFS {
		return fstest.MapFS{
			".github/workflows/coverage.yml": {Data: []byte(coverage)},
			".github/workflows/gui.yml":      {Data: []byte(gui)},
			".github/workflows/lint.yml":     {Data: []byte("jobs:\n  lint:\n    steps:\n      - run: make lint\n")},
		}
	}
	if issues := CheckGUIWorkflows(workflows(good)); len(issues) != 0 {
		t.Errorf("rejected a complete workflow: %v", issues)
	}
	rejected := map[string]struct{ gui, want string }{
		"plain build":  {strings.Replace(good, "make build-cover", "go build -o bin/kago ./cmd/kago", 1), "without make build-cover"},
		"no schedule":  {strings.Replace(good, "  schedule:\n    - cron: \"0 5 * * 1\"\n", "  push:\n", 1), "without a schedule"},
		"approve only": {strings.Replace(strings.Replace(good, "kago run", "kago snapshot update", 1), "make build-cover", "make build", 1), "without make build-cover"},
	}
	for name, c := range rejected {
		issues := CheckGUIWorkflows(workflows(c.gui))
		if len(issues) != 1 || !strings.Contains(issues[0], c.want) {
			t.Errorf("%s: want one issue containing %q, got %v", name, c.want, issues)
		}
	}
	unmerged := workflows(good)
	unmerged[".github/workflows/coverage.yml"] = &fstest.MapFile{Data: []byte(strings.Replace(coverage, "gui.yml ", "", 1))}
	if issues := CheckGUIWorkflows(unmerged); len(issues) != 1 || !strings.Contains(issues[0], "does not merge its coverage") {
		t.Errorf("unmerged: got %v", issues)
	}
}
