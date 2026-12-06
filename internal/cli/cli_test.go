package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExitCodes(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
	}{{nil, 0}, {[]string{"explain", "--help"}, 0}, {[]string{"explain", "-h"}, 0}, {[]string{"help"}, 0}, {[]string{"version"}, 0}, {[]string{"unknown"}, 3}, {[]string{"snapshot"}, 3}, {[]string{"run", "--parallel", "0"}, 3}, {[]string{"run", "--bad"}, 3}, {[]string{"run", "--help"}, 0}, {[]string{"run", t.TempDir()}, 3}} {
		var out bytes.Buffer
		if got := Run(context.Background(), tc.args, &out, &out); got != tc.code {
			t.Fatalf("%v: %d want %d: %s", tc.args, got, tc.code, out.String())
		}
	}
}
func TestDiscovery(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"b.kago.yaml", "a.kago.yaml", "unrelated.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("bad"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	paths, err := discover([]string{dir, filepath.Join(dir, "a.kago.yaml")})
	if err != nil || len(paths) != 2 || filepath.Base(paths[0]) != "a.kago.yaml" {
		t.Fatal(paths, err)
	}
	if _, err := loadJobs([]string{dir}); err == nil {
		t.Fatal("invalid spec accepted")
	}
}

func TestNormalizedMetricCollisions(t *testing.T) {
	dir := t.TempDir()
	source := `version: "1"
app: {command: app, size: [8, 8]}
scenarios:
  - name: Case
    steps: [{key: x, measure: op}]
  - name: case
    steps: [{key: x, measure: other}]
`
	path := filepath.Join(dir, "case.kago.yaml")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadJobs([]string{path}); err == nil {
		t.Fatal("normalized collision accepted")
	}
}

func TestExplainCaptureAndDependencies(t *testing.T) {
	for code, want := range map[string]string{"KGO4003": "allow_blank", "KGO4004": "mesa-vulkan-drivers", "KGO4005": "app.size"} {
		var out bytes.Buffer
		if status := Run(context.Background(), []string{"explain", code}, &out, &out); status != 0 || !strings.Contains(out.String(), want) {
			t.Fatalf("%s: exit %d: %s", code, status, out.String())
		}
	}
}
