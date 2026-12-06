//go:build e2e

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/cli"
	"github.com/nao1215/kago/internal/engine"
	"github.com/nao1215/kago/internal/process"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func invoke(t *testing.T, path, artifacts string, extra ...string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var output bytes.Buffer
	args := append([]string{"run", "--debug-steps", "--parallel", "2", "--artifacts-dir", artifacts}, extra...)
	args = append(args, path)
	code := cli.Run(ctx, args, &output, &output)
	t.Log(output.String())
	return code
}
func TestHeadlessContracts(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path, err := fixture(dir, app, "driver")
	if err != nil {
		t.Fatal(err)
	}
	artifacts := filepath.Join(dir, "trace")
	if code := invoke(t, path, artifacts, "--update-snapshots"); code != 0 {
		if _, err := os.Stat(filepath.Join(dir, "__screens__", "linux-x11-320x240", "input", "key.png")); err == nil {
			t.Run("input-pixels", func(t *testing.T) { verifyPixels(t, filepath.Join(dir, "__screens__", "linux-x11-320x240", "input")) })
		}
		t.Fatalf("approval exit %d", code)
	}
	for range 2 {
		if code := invoke(t, path, artifacts); code != 0 {
			t.Fatalf("repeat exit %d", code)
		}
	}
	verifyPixels(t, filepath.Join(dir, "__screens__", "linux-x11-320x240", "input"))
	verifyTrace(t, artifacts)
	verifyPopup(t, filepath.Join(dir, "__screens__", "linux-x11-320x240", "popup", "open.png"))
	t.Run("changed-masked-region", func(t *testing.T) {
		// #nosec G304 G703 -- This fixture path is inside the test-owned temporary directory.
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// #nosec G304 G703 -- This fixture path is inside the test-owned temporary directory.
		if err := os.WriteFile(path, []byte(strings.Replace(string(data), "- key: m", "- key: r", 1)), 0600); err != nil {
			t.Fatal(err)
		}
		defer func() {
			// #nosec G304 G703 -- This fixture path is inside the test-owned temporary directory.
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Error(err)
			}
		}()
		if code := invoke(t, path, artifacts); code != 0 {
			t.Fatalf("masked difference exit %d", code)
		}
	})
	t.Run("failure-diff", func(t *testing.T) {
		// #nosec G304 G703 -- Paths are fixtures and artifacts inside the test-owned temporary directory.
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		changed := strings.Replace(string(data), "- key: x", "- key: r", 1)
		// #nosec G703 -- Paths are fixtures and artifacts inside the test-owned temporary directory.
		if err := os.WriteFile(path, []byte(changed), 0600); err != nil {
			t.Fatal(err)
		}
		defer func() {
			// #nosec G703 -- Paths are fixtures and artifacts inside the test-owned temporary directory.
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Error(err)
			}
		}()
		if code := invoke(t, path, artifacts); code != 1 {
			t.Fatalf("changed output exit %d", code)
		}
		for _, suffix := range []string{"actual", "approved", "diff"} {
			if _, err := os.Stat(filepath.Join(artifacts, "input", "key-"+suffix+".png")); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("extra-baseline", func(t *testing.T) {
		extra := filepath.Join(dir, "__screens__", "linux-x11-320x240", "parallel", "extra.png")
		if err := os.WriteFile(extra, []byte("unused"), 0600); err != nil {
			t.Fatal(err)
		}
		if code := invoke(t, path, artifacts); code != 1 {
			t.Fatalf("extra baseline exit %d", code)
		}
		if code := invoke(t, path, artifacts, "--update-snapshots"); code != 0 {
			t.Fatalf("prune exit %d", code)
		}
		if _, err := os.Stat(extra); !os.IsNotExist(err) {
			t.Fatal("approval did not prune extra baseline")
		}
	})
}
func verifyPixels(t *testing.T, dir string) {
	t.Helper()
	expected := map[string]color.RGBA{"initial": {R: 0x18, G: 0x30, B: 0x46, A: 255}, "key": {R: 0xd3, G: 0x54, A: 255}, "click": {R: 0x29, G: 0x80, B: 0xb9, A: 255}, "drag": {R: 0x16, G: 0xa0, B: 0x85, A: 255}, "animation-finished": {R: 0x34, G: 0x49, B: 0x5e, A: 255}}
	for name, want := range expected {
		verifyPixel(t, filepath.Join(dir, name+".png"), want)
	}
}
func verifyPixel(t *testing.T, path string, want color.RGBA) {
	t.Helper()
	// #nosec G304 -- The path selects a test-owned captured image.
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := engine.DecodePNG(f)
	if closeErr := f.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if got := img.RGBAAt(100, 100); got != want {
		t.Fatalf("%s pixel = %v want %v", path, got, want)
	}
}

func TestHeadlessAnimationAfterInput(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "animation.kago.yaml")
	source := "version: \"1\"\napp:\n  command: " + app + "\n  size: [320, 240]\nsettling: {quiet: 60ms, timeout: 3s}\nscenarios:\n  - name: animation\n    steps:\n      - key: a\n      - shot: finished\n"
	// #nosec G304 G703 -- The fixture is inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := invoke(t, path, filepath.Join(dir, "trace"), "--update-snapshots"); code != 0 {
		t.Fatalf("animation exit %d", code)
	}
	// The app draws states eight and nine during animation, then state seven.
	// No ready signal or extra wait can conceal an early automatic settle.
	verifyPixel(t, filepath.Join(dir, "__screens__", "linux-x11-320x240", "animation", "finished.png"), color.RGBA{R: 0x34, G: 0x49, B: 0x5e, A: 255})
}

func verifyTrace(t *testing.T, dir string) {
	t.Helper()
	// #nosec G304 -- Paths are fixtures and artifacts inside the test-owned temporary directory.
	data, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var results []engine.Result
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 4 || len(results[0].Steps) < 20 {
		t.Fatal("incomplete trace")
	}
	for _, r := range results {
		for _, s := range r.Steps {
			for _, name := range []string{s.Before, s.After} {
				if name == "" {
					t.Fatal("missing thumbnail")
				}
				if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestHeadlessCancellation(t *testing.T) {
	app, binary := os.Getenv("KAGO_TESTAPP"), os.Getenv("KAGO_BIN")
	if app == "" || binary == "" {
		t.Fatal("KAGO_TESTAPP and KAGO_BIN must identify built executables")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	artifacts := filepath.Join(dir, "artifacts")
	scenarioDir := filepath.Join(artifacts, "cancel")
	if err := os.MkdirAll(scenarioDir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "cancel.kago.yaml")
	source := "version: \"1\"\napp:\n  command: " + app + "\n  size: [320, 240]\nscenarios:\n  - name: cancel\n    steps:\n      - wait: {for: 60s}\n"
	// #nosec G304 G703 -- This fixture path is inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	log := process.NewLog()
	env := append(os.Environ(), "TMPDIR="+dir)
	child, err := process.Start(ctx, binary, []string{"run", "--debug-steps", "--parallel", "1", "--artifacts-dir", artifacts, path}, env, "", log)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Stop()
	timer := time.NewTicker(10 * time.Millisecond)
	defer timer.Stop()
	for {
		if _, err := os.Stat(filepath.Join(scenarioDir, "001-before-state.json")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("step did not start", log.String())
		case <-child.Done():
			t.Fatal("CLI exited before step", log.String())
		case <-timer.C:
		}
	}
	owned, err := os.FindProcess(child.PID())
	if err != nil {
		t.Fatal(err)
	}
	if err := owned.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err == nil || err.Error() != "exit status 4" {
		t.Fatalf("interrupt result %v: %s", err, log.String())
	}
	// #nosec G304 -- The report is inside the test-owned artifact directory.
	data, err := os.ReadFile(filepath.Join(artifacts, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var results []engine.Result
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || len(results[0].Steps) != 1 {
		t.Fatal("missing cancellation trace")
	}
	runtimeDir, ok := results[0].Steps[0].BeforeState["runtime_directory"].(string)
	if !ok || runtimeDir == "" {
		t.Fatal("missing owned runtime directory")
	}
	if _, err := os.Stat(runtimeDir); !os.IsNotExist(err) {
		t.Fatal("socket runtime survived cancellation", runtimeDir, err)
	}
	for _, pattern := range []string{"kago-display-*", "kago-scenario-*"} {
		paths, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil || len(paths) != 0 {
			t.Fatalf("resources remain: %v %v", paths, err)
		}
	}
}

func TestVocabularyHeadless(t *testing.T) {
	dir := t.TempDir()
	retainFailure(t, dir)
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP is required")
	}
	path, err := fixture(dir, app, "vocabulary")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "setup.txt"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	artifacts := filepath.Join(dir, "trace")
	if code := invoke(t, path, artifacts, "--update-snapshots"); code != 0 {
		t.Fatal(code)
	}
	if code := invoke(t, path, artifacts); code != 0 {
		t.Fatal(code)
	}
}

func retainFailure(t *testing.T, dir string) {
	t.Helper()
	t.Cleanup(func() {
		destination := os.Getenv("KAGO_E2E_ARTIFACTS")
		if !t.Failed() || destination == "" {
			return
		}
		// #nosec G703 -- The maintainer selects the directory for retained E2E evidence.
		if err := os.MkdirAll(destination, 0700); err != nil {
			t.Error(err)
			return
		}
		target, err := os.MkdirTemp(destination, strings.ReplaceAll(t.Name(), "/", "_")+"-")
		if err != nil {
			t.Error(err)
			return
		}
		if err := os.CopyFS(target, os.DirFS(dir)); err != nil {
			t.Error(err)
		}
		t.Log("failure evidence:", target)
	})
}

func verifyPopup(t *testing.T, path string) {
	t.Helper()
	// #nosec G304 -- This baseline belongs to the test-owned directory.
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	frame, err := engine.DecodePNG(f)
	if err != nil {
		t.Fatal(err)
	}
	if frame.RGBAAt(100, 100) != (color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255}) {
		t.Fatal("owned popup absent from capture")
	}
	if frame.RGBAAt(10, 100) != (color.RGBA{R: 0x18, G: 0x30, B: 0x46, A: 255}) {
		t.Fatal("popup changed the surrounding client")
	}
}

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
	for _, extra := range [][]string{{"--update-snapshots"}, {}} {
		args := append([]string{"--metrics-out", metrics, "--parallel", "8"}, extra...)
		if code := invoke(t, path, artifacts, args...); code != 0 {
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
	samples := 0
	for _, step := range results[0].Steps {
		if m := step.Measurement; m != nil {
			samples++
			if m.Duration < 200*time.Millisecond || m.Duration > 350*time.Millisecond {
				t.Fatalf("250ms redraw measured as %s", m.Duration)
			}
			if step.WaitDuration-m.Duration < 350*time.Millisecond {
				t.Fatal("quiet period missing from wait")
			}
			if m.RSS == 0 {
				t.Fatal("empty resident sample")
			}
		}
	}
	if samples != 3 {
		t.Fatal("missing repeated samples", samples)
	}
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
	seen := map[string]bool{}
	for _, item := range document.(map[string]any)["metrics"].([]any) {
		name := item.(map[string]any)["name"].(string)
		if seen[name] {
			t.Fatal("duplicate metric", name)
		}
		seen[name] = true
	}
	if len(seen) != 3 || !seen["measurement.delayed"] || !seen["measurement.delayed.rss"] || !seen["measurement.rss_end"] {
		t.Fatal("metric namespace changed", seen)
	}
}

func TestHeadlessMeasuredAnimation(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	for _, wait := range []string{
		"{ready: true}",
		"{stable: 350ms, timeout: 2s, masks: [[290, 210, 30, 30]]}",
		"{screen: target, timeout: 2s, masks: [[290, 210, 30, 30]]}",
	} {
		t.Run(wait, func(t *testing.T) {
			dir := t.TempDir()
			retainFailure(t, dir)
			path := filepath.Join(dir, "animation.kago.yaml")
			source := "version: '1'\napp:\n  command: " + app + "\n  size: [320, 240]\n  env: {KAGO_READY: '{{work}}/ready'}\n  signal: {file: '{{work}}/ready', value: idle, duration: 450ms, timeout: 2s}\nsettling: {quiet: 400ms, timeout: 2s}\nscenarios:\n  - name: animation\n    steps:\n      - key: d\n      - shot: target\n      - key: r\n      - key: g\n        measure: redraw\n      - wait: " + wait + "\n      - shot: {name: final, masks: [[290, 210, 30, 30]]}\n"
			// #nosec G703 -- The fixture is written inside this test's temporary directory.
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			artifacts := filepath.Join(dir, "trace")
			for _, extra := range [][]string{{"--update-snapshots"}, {}} {
				if code := invoke(t, path, artifacts, extra...); code != 0 {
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
			if len(steps) != 6 || m == nil || m.RSS == 0 || m.Duration < 200*time.Millisecond || m.Duration > 350*time.Millisecond {
				t.Fatalf("animation completion measurement: %+v", m)
			}
			if wait == "{ready: true}" && steps[4].WaitDuration+steps[3].InputDuration-m.Duration < 450*time.Millisecond {
				t.Fatal("ready hold was added to measured latency or not confirmed")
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
		"      - key: x\n        measure: unchanged\n      - wait: {stable: 100ms, timeout: 1s, masks: [[0, 0, 320, 240]]}\n",
	} {
		dir := t.TempDir()
		retainFailure(t, dir)
		path := filepath.Join(dir, "unchanged.kago.yaml")
		source := "version: '1'\napp: {command: " + app + ", size: [320, 240]}\nsettling: {quiet: 100ms, timeout: 1s}\nscenarios:\n  - name: no-change\n    steps:\n" + steps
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
