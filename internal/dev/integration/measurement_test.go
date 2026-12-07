//go:build e2e && linux

package integration

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/engine"
)

func TestHeadlessMeasurements(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path, err := fixture(dir, app, "measurement")
	if err != nil {
		t.Fatal(err)
	}
	artifacts := filepath.Join(dir, "trace")
	metrics := filepath.Join(dir, "metrics.json")
	timeline := filepath.Join(dir, "timeline")
	t.Setenv("KAGO_TIMELINE", timeline)
	for _, kago := range []func(*testing.T, string, string, ...string) int{approve, invoke} {
		// #nosec G703 -- The timeline is inside this test's temporary directory.
		if err := os.Remove(timeline); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if code := kago(t, path, artifacts, "--metrics-out", metrics, "--parallel", "8"); code != 0 {
			t.Fatalf("measured run exit %d", code)
		}
		validateMetricsFile(t, metrics)
	}
	// #nosec G304 -- The report and fixture are inside the test-owned directory.
	data, err := os.ReadFile(filepath.Join(artifacts, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var results []engine.Result
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatal(err)
	}
	var samples []time.Duration
	for _, step := range results[0].Steps {
		if m := step.Measurement; m != nil {
			samples = append(samples, m.Duration)
			if step.WaitDuration-m.Duration < 350*time.Millisecond {
				t.Fatal("quiet period missing from wait")
			}
			if m.RSS == 0 {
				t.Fatal("empty resident sample")
			}
		}
	}
	if len(samples) != 3 {
		t.Fatal("missing repeated samples", samples)
	}
	verifyLatency(t, timeline, "drawn", samples...)
	// #nosec G304 G703 -- The fixture is inside the test-owned directory.
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	source = bytes.Replace(source, []byte("      - shot: final"), []byte("      - key: r\n      - shot: final"), 1)
	// #nosec G703 -- The fixture is inside the test-owned directory.
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	if code := invoke(t, path, artifacts, "--metrics-out", metrics); code != 1 {
		t.Fatalf("shot failure exit %d", code)
	}
	validateMetricsFile(t, metrics)
}

func TestHeadlessMeasuredAnimation(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	for name, wait := range map[string]string{
		"file":       "{file: ready, equals: idle, stable_for: 450ms, timeout: 2s}",
		"stable_for": "{stable_for: 350ms, timeout: 2s, masks: [[290, 210, 30, 30]]}",
		"screen":     "{screen: target, timeout: 2s, masks: [[290, 210, 30, 30]]}",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			retainFailure(t, dir)
			path := filepath.Join(dir, "animation.kago.yaml")
			source := "version: '1'\napp:\n  command: " + app + "\n  size: [320, 240]\n  env: {KAGO_READY: '${workdir}/ready'}\n  ready: {file: ready, equals: idle, stable_for: 450ms, timeout: 2s}\nsettling: {stable_for: 400ms, timeout: 15s}\nscenarios:\n  - name: animation\n    steps:\n      - key: d\n      - shot: target\n      - key: r\n      - key: g\n        measure: redraw\n      - wait: " + wait + "\n      - shot: {name: final, masks: [[290, 210, 30, 30]]}\n"
			// #nosec G703 -- The fixture is written inside this test's temporary directory.
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			artifacts := filepath.Join(dir, "trace")
			timeline := filepath.Join(dir, "timeline")
			t.Setenv("KAGO_TIMELINE", timeline)
			for _, kago := range []func(*testing.T, string, string, ...string) int{approve, invoke} {
				// #nosec G703 -- The timeline is inside this test's temporary directory.
				if err := os.Remove(timeline); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if code := kago(t, path, artifacts); code != 0 {
					t.Fatalf("measured animation exit %d", code)
				}
			}
			// #nosec G304 -- The report is generated inside this test's directory.
			data, err := os.ReadFile(filepath.Join(artifacts, "report.json"))
			if err != nil {
				t.Fatal(err)
			}
			var results []engine.Result
			if err := json.Unmarshal(data, &results); err != nil {
				t.Fatal(err)
			}
			steps := results[0].Steps
			m := steps[3].Measurement
			if len(steps) != 6 || m == nil || m.RSS == 0 {
				t.Fatalf("animation completion measurement: %+v", m)
			}
			// The file wait completes when idle is written, the others when the redraw shows.
			end := "drawn"
			if name == "file" {
				end = "idle"
			}
			verifyLatency(t, timeline, end, m.Duration)
			if name == "file" && steps[4].WaitDuration+steps[3].InputDuration-m.Duration < 450*time.Millisecond {
				t.Fatal("file hold was added to measured latency or not confirmed")
			}
			if name == "stable_for" && steps[4].WaitDuration-m.Duration < 350*time.Millisecond {
				t.Fatal("quiet period was added to measured latency or not confirmed")
			}
			if steps[3].WaitDuration != 0 || steps[4].WaitDuration == 0 {
				t.Fatal("completion wait was duplicated or omitted")
			}
		})
	}
}

func TestHeadlessNoVisibleChangeMeasurement(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	for _, steps := range []string{
		"      - key: x\n      - key: x\n        measure: unchanged\n",
		"      - key: x\n        measure: unchanged\n      - wait: {stable_for: 100ms, timeout: 1s, masks: [[0, 0, 320, 240]]}\n",
	} {
		dir := t.TempDir()
		retainFailure(t, dir)
		path := filepath.Join(dir, "unchanged.kago.yaml")
		source := "version: '1'\napp: {command: " + app + ", size: [320, 240]}\nsettling: {stable_for: 100ms, timeout: 15s}\nscenarios:\n  - name: no-change\n    steps:\n" + steps
		// #nosec G703 -- The fixture is written inside this test's temporary directory.
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		artifacts := filepath.Join(dir, "trace")
		if code := invoke(t, path, artifacts, "--metrics-out", filepath.Join(dir, "metrics.json")); code != 4 {
			t.Fatalf("unchanged measurement exit %d", code)
		}
		// #nosec G304 -- The report is generated inside this test's directory.
		data, err := os.ReadFile(filepath.Join(artifacts, "report.json"))
		if err != nil {
			t.Fatal(err)
		}
		var results []engine.Result
		if err := json.Unmarshal(data, &results); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(results[0].Error, `KGO4002: measure "no-change.unchanged": no visible change after input`) {
			t.Fatal(results[0].Error)
		}
		for _, step := range results[0].Steps {
			if step.Measurement != nil {
				t.Fatal("unchanged pixels exported a sample")
			}
		}
	}
}
