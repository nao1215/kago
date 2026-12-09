//go:build e2e && (linux || windows || darwin)

package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/engine"
	"github.com/santhosh-tekuri/jsonschema/v6"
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
			// The latency starts when the input is sent and the wait once it
			// was delivered, so the wait covers the quiet period only with
			// the delivery time added, as below.
			if step.WaitDuration+step.InputDuration-m.Duration < 350*time.Millisecond {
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
	for name, until := range map[string]string{
		"file":   "{file: ready, equals: idle, stable_for: 450ms, timeout: 2s}",
		"pixels": "{pixels: unchanged, stable_for: 350ms, timeout: 2s, masks: [[290, 210, 30, 30]]}",
		"screen": "{screen: target, timeout: 2s}",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			retainFailure(t, dir)
			path := filepath.Join(dir, "animation.kago.yaml")
			source := "version: '1'\napp:\n  command: " + app + "\n  size: [320, 240]\n  env: {KAGO_READY: '${workdir}/ready', KAGO_INPUT_LOG: '${workdir}/input'}\n  idle: {file: ready, equals: idle, stable_for: 450ms, timeout: 2s}\nsettling: {stable_for: 400ms, timeout: 15s}\nscenarios:\n  - name: animation\n    steps:\n      - key: d\n      - shot: {name: target, masks: [[290, 210, 30, 30]]}\n      - key: r\n      - key: g\n        record: {name: redraw, until: " + until + "}\n      - shot: {name: final, masks: [[290, 210, 30, 30]]}\n"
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
					// #nosec G304 -- The log is written inside this test's directory.
					read, err := os.ReadFile(filepath.Join(dir, "input"))
					t.Fatalf("measured animation exit %d; the client read %q (%v)", code, read, err)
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
			if len(steps) != 5 || m == nil || m.RSS == 0 {
				t.Fatalf("animation completion measurement: %+v", m)
			}
			// The file wait completes when idle is written, the others when the redraw shows.
			end := "drawn"
			if name == "file" {
				end = "idle"
			}
			verifyLatency(t, timeline, end, m.Duration)
			if name == "file" && steps[3].WaitDuration+steps[3].InputDuration-m.Duration < 450*time.Millisecond {
				t.Fatal("file hold was added to measured latency or not confirmed")
			}
			// The latency starts when the input is sent and the until wait
			// once it was delivered, so both bounds add the delivery time.
			if name == "pixels" && steps[3].WaitDuration+steps[3].InputDuration-m.Duration < 350*time.Millisecond {
				t.Fatal("quiet period was added to measured latency or not confirmed")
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
		"      - key: x\n      - key: x\n        record: unchanged\n",
		"      - key: x\n        record: {name: unchanged, until: {pixels: unchanged, stable_for: 100ms, timeout: 1s, masks: [[0, 0, 320, 240]]}}\n",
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
		if !strings.Contains(results[0].Error, `KGO4002: record "no-change.unchanged": no visible change after input`) {
			t.Fatal(results[0].Error)
		}
		for _, step := range results[0].Steps {
			if step.Measurement != nil {
				t.Fatal("unchanged pixels exported a sample")
			}
		}
	}
}

// latencySlack bounds how much later than the application's own redraw kago
// may report it: delivering the key before the application reads it, and
// observing the redraw. On CI both took under 2ms in 138 samples under X11,
// while the runner sometimes stalled the application or the X server for
// hundreds of milliseconds, which a fixed bound on the measured duration
// cannot tell from a measurement that includes the quiet period or a hold.
// The Windows driver observes a redraw later: it samples the screen every
// 15 ms, the desktop composes a redraw at the next frame, and the engine
// stamps a change once its capture returned, and PrintWindow took 60 to
// 80 ms on the runner, so a change made during a capture is stamped after a
// second one (measured 60 to 125 ms over the application's span). The
// bound stays below the 400 ms quiet interval the measurement must not hold.
var latencySlack = map[string]time.Duration{"": 100 * time.Millisecond, "wayland": 100 * time.Millisecond, "windows": 250 * time.Millisecond, "macos": 250 * time.Millisecond}[display]

func validateMetricsFile(t *testing.T, path string) {
	t.Helper()
	schema, err := jsonschema.NewCompiler().Compile("../../engine/testdata/himorime-metrics.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The metrics file belongs to the test.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(document); err != nil {
		t.Fatal(err)
	}
	var metrics struct {
		Metrics []struct{ Name string }
	}
	if err := json.Unmarshal(data, &metrics); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, metric := range metrics.Metrics {
		name := metric.Name
		if seen[name] {
			t.Fatal("duplicate metric", name)
		}
		seen[name] = true
	}
	if len(seen) != 3 || !seen["measurement.delayed"] || !seen["measurement.delayed.rss"] || !seen["measurement.rss_end"] {
		t.Fatal("metric namespace changed", seen)
	}
}

// verifyLatency compares measured, the samples of a scenario in order, with
// the testapp's timeline, which records when it read each delayed redraw key
// (input) and when it wrote idle and drew the redraw. The last samples pair
// with the last keys, because a scenario may press a delayed redraw key
// before its measured ones. kago's measurement starts before the key is read
// and ends after the end event, and adds no more than latencySlack.
func verifyLatency(t *testing.T, path, end string, measured ...time.Duration) {
	t.Helper()
	// #nosec G304 -- The timeline is inside this test's temporary directory.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var spans []time.Duration
	var input int64
	for line := range strings.Lines(string(data)) {
		var event string
		var nanos int64
		if _, err := fmt.Sscanf(line, "%s %d", &event, &nanos); err != nil {
			t.Fatal(err)
		}
		switch {
		case event == "input":
			input = nanos
		case event == end && input != 0:
			spans = append(spans, time.Duration(nanos-input))
			input = 0
		}
	}
	if len(spans) < len(measured) {
		t.Fatalf("incomplete testapp timeline for %d samples:\n%s", len(measured), data)
	}
	spans = spans[len(spans)-len(measured):]
	for i, m := range measured {
		// Separate processes read the wall clock, so allow a millisecond of skew.
		if m < spans[i]-time.Millisecond || m > spans[i]+latencySlack {
			t.Fatalf("sample %d measured %s, the testapp took %s from reading the key to %s", i+1, m, spans[i], end)
		}
	}
}
