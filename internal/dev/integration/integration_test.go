//go:build e2e && linux

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/cli"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linux"
	"github.com/nao1215/kago/internal/engine"
	"github.com/nao1215/kago/internal/process"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// invoke runs the spec with kago run and returns the exit code.
func invoke(t *testing.T, path, artifacts string, extra ...string) int {
	t.Helper()
	return kago(t, []string{"run"}, path, artifacts, extra...)
}

// approve runs the spec with kago snapshot update and returns the exit code.
func approve(t *testing.T, path, artifacts string, extra ...string) int {
	t.Helper()
	return kago(t, []string{"snapshot", "update"}, path, artifacts, extra...)
}

func kago(t *testing.T, command []string, path, artifacts string, extra ...string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var output bytes.Buffer
	args := append(append(command, "--debug-steps", "--parallel", "2", "--artifacts-dir", artifacts), extra...)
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
	if code := approve(t, path, artifacts); code != 0 {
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
		if code := approve(t, path, artifacts); code != 0 {
			t.Fatalf("prune exit %d", code)
		}
		if _, err := os.Stat(extra); !os.IsNotExist(err) {
			t.Fatal("approval did not prune extra baseline")
		}
	})
}
func verifyPixels(t *testing.T, dir string) {
	t.Helper()
	// delayed is the redraw the application finishes 250 ms after the key, while
	// its ready file says busy; the spec has no wait before that shot.
	expected := map[string]color.RGBA{"initial": {R: 0x18, G: 0x30, B: 0x46, A: 255}, "key": {R: 0xd3, G: 0x54, A: 255}, "click": {R: 0x29, G: 0x80, B: 0xb9, A: 255}, "drag": {R: 0x16, G: 0xa0, B: 0x85, A: 255}, "delayed": {R: 0xd3, G: 0x54, A: 255}, "animation-finished": {R: 0x34, G: 0x49, B: 0x5e, A: 255}}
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
	source := "version: \"1\"\napp:\n  command: " + app + "\n  size: [320, 240]\nsettling: {stable_for: 60ms, timeout: 15s}\nscenarios:\n  - name: animation\n    steps:\n      - key: a\n      - shot: finished\n"
	// #nosec G304 G703 -- The fixture is inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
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
	source := "version: \"1\"\napp:\n  command: " + app + "\n  size: [320, 240]\nscenarios:\n  - name: cancel\n    steps:\n      - wait: {delay: 60s}\n"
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
	t.Cleanup(func() {
		if _, _, err := child.Stop(); err != nil {
			t.Error(err)
		}
	})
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
	if code := approve(t, path, artifacts); code != 0 {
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
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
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

// TestHeadlessShapedPopup checks that capture composites an override-redirect
// popup through its SHAPE bounding region: the popup at (80, 80, 80x60) keeps
// only its left half, and the subject shows through the right half.
func TestHeadlessShapedPopup(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "shaped.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], env: {KAGO_SHAPED_POPUP: '1'}}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios: [{name: shaped, steps: [{key: p}, {shot: open}]}]\n", app)
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("shaped popup exit %d", code)
	}
	// #nosec G304 -- The baseline is generated inside this test's directory.
	data, err := os.ReadFile(filepath.Join(dir, "__screens__", "linux-x11-320x240", "shaped", "open.png"))
	if err != nil {
		t.Fatal(err)
	}
	frame, err := engine.DecodePNG(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		x, y int
		want color.RGBA
	}{{100, 100, color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255}}, {140, 100, color.RGBA{R: 0x18, G: 0x30, B: 0x46, A: 255}}} {
		if got := frame.RGBAAt(check.x, check.y); got != check.want {
			t.Fatalf("pixel (%d, %d) = %v want %v", check.x, check.y, got, check.want)
		}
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

// latencySlack bounds how much later than the application's own redraw kago
// may report it: delivering the key before the application reads it, and
// observing the redraw. On CI both took under 2ms in 138 samples, while the
// runner sometimes stalled the application or the X server for hundreds of
// milliseconds, which a fixed bound on the measured duration cannot tell
// from a measurement that includes the quiet period or a hold.
const latencySlack = 100 * time.Millisecond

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

func TestHeadlessWindowLifecycle(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	for _, mode := range []string{"KAGO_NO_PID", "KAGO_LAUNCH_CHILD", "KAGO_SPLASH", "KAGO_CHILD_FOCUS"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			retainFailure(t, dir)
			path := filepath.Join(dir, "lifecycle.kago.yaml")
			source := fmt.Sprintf("version: '1'\napp:\n  command: %s\n  size: [320, 240]\n  env: {%s: '1'}\nsettling: {stable_for: 600ms, timeout: 15s}\nscenarios:\n  - name: lifecycle\n    steps:\n      - shot: startup\n      - key: x\n      - shot: received\n      - key: f6\n      - shot: dialog\n        window: active\n      - key: esc\n        window: active\n      - shot: closed\n      - key: f7\n      - shot: second\n", app, mode)
			// #nosec G703 -- The YAML path is inside the test-owned temporary directory.
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			for _, kago := range []func(*testing.T, string, string, ...string) int{approve, invoke} {
				if code := kago(t, path, filepath.Join(dir, "trace")); code != 0 {
					t.Fatalf("lifecycle exit %d", code)
				}
			}
			base := filepath.Join(dir, "__screens__", "linux-x11-320x240", "lifecycle")
			if mode == "KAGO_SPLASH" {
				verifyPixel(t, filepath.Join(base, "startup.png"), color.RGBA{R: 0x34, G: 0x49, B: 0x5e, A: 255})
			}
			verifyPixel(t, filepath.Join(base, "dialog.png"), color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255})
			verifyPixel(t, filepath.Join(base, "closed.png"), color.RGBA{R: 0xd3, G: 0x54, A: 255})
			verifyPixel(t, filepath.Join(base, "received.png"), color.RGBA{R: 0xd3, G: 0x54, A: 255})
			verifyPixel(t, filepath.Join(base, "second.png"), color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255})
			// #nosec G304 -- The report was written inside the test-owned artifact directory.
			data, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
			if err != nil {
				t.Fatal(err)
			}
			var results []engine.Result
			if err := json.Unmarshal(data, &results); err != nil {
				t.Fatal(err)
			}
			steps := results[0].Steps
			first, last := steps[0].BeforeState, steps[len(steps)-1].AfterState
			if first["captured_window"] != last["captured_window"] {
				t.Fatal("second normal client replaced the scenario subject")
			}
			for _, step := range steps {
				// After key input to the subject, focus must remain on its child widget.
				if mode == "KAGO_CHILD_FOCUS" && step.Step.Key != nil && step.Step.Window == "" && step.AfterState["window"] == step.AfterState["input_focus"] {
					t.Fatalf("child widget focus was stolen by key %s", *step.Step.Key)
				}
			}
		})
	}
}

func TestHeadlessUnicodeDelivery(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "unicode.kago.yaml")
	typed := filepath.Join(dir, "typed")
	// More distinct characters than the keymap has spare keycodes force reuse; the
	// repeated prefix must still decode after its keycodes were reassigned.
	var kanji strings.Builder
	for r := rune(0x4e00); r < 0x4e00+400; r++ {
		kanji.WriteRune(r)
	}
	want := "日本語é" + kanji.String() + "日本語é"
	source := fmt.Sprintf("version: '1'\napp:\n  command: %s\n  size: [320, 240]\n  env: {KAGO_TYPED: %q}\nsettling: {stable_for: 500ms, timeout: 20s}\nscenarios:\n  - name: unicode\n    steps:\n      - type: '%s'\n      - shot: delivered\n", app, typed, want)
	// #nosec G703 -- The YAML path is inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("Unicode exit %d", code)
	}
	// #nosec G304 -- The path is the test-owned application's receipt file.
	data, err := os.ReadFile(typed)
	if err != nil || string(data) != want {
		t.Fatalf("decoded input %q: %v", data, err)
	}
}

// TestHeadlessUnicodeKeymapBeforeKeys checks that a type step makes every
// keymap change it needs before its first key event: Tk dropped the second of
// three remapped characters when a keymap change arrived between their keys.
func TestHeadlessUnicodeKeymapBeforeKeys(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "premap.kago.yaml")
	events := filepath.Join(dir, "events")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], env: {KAGO_EVENT_LOG: %q}}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios: [{name: premap, steps: [{type: '日本語é'}]}]\n", app, events)
	// #nosec G703 -- The YAML path is inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := invoke(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("premap exit %d", code)
	}
	// #nosec G304 -- The path is the test-owned application's event log.
	data, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	log := strings.Fields(string(data))
	first := slices.Index(log, "key")
	if first < 0 || strings.Count(string(data), "key") != 4 {
		t.Fatalf("want four key presses: %v", log)
	}
	if slices.Contains(log[first:], "mapping") {
		t.Fatalf("keymap changed between the key presses of one type step: %v", log)
	}
}

// TestHeadlessDoubleClickGap checks that the presses of a double-click reach
// the client apart in server time but inside a double-click interval:
// Chromium counted presses without a gap as two single clicks.
func TestHeadlessDoubleClickGap(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "double.kago.yaml")
	events := filepath.Join(dir, "events")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], env: {KAGO_EVENT_LOG: %q}}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios: [{name: double, steps: [{click: [100, 100], times: 2}]}]\n", app, events)
	// #nosec G703 -- The YAML path is inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := invoke(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("double-click exit %d", code)
	}
	// #nosec G304 -- The path is the test-owned application's event log.
	data, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	var presses []int
	for _, line := range strings.Fields(string(data)) {
		if time, ok := strings.CutPrefix(line, "press@"); ok {
			n, err := strconv.Atoi(time)
			if err != nil {
				t.Fatal(err)
			}
			presses = append(presses, n)
		}
	}
	if len(presses) != 2 {
		t.Fatalf("want two presses: %q", data)
	}
	if gap := presses[1] - presses[0]; gap < 20 || gap > 200 {
		t.Fatalf("presses %d ms apart, want 20 to 200", gap)
	}
}

func TestHeadlessSubjectWindow(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "subject.kago.yaml")
	source := fmt.Sprintf(`version: '1'
app: {command: %q, size: [320, 240]}
settling: {stable_for: 600ms, timeout: 15s}
scenarios:
  - name: subject
    steps:
      - shot: startup
      - key: f7
      - shot: main-with-second
      - shot: secondary
        window: active
      - key: x
        window: active
      - shot: secondary-input
        window: active
      - shot: returned
      - key: x
      - shot: main-input
      - key: f8
      - shot: remapped
`, app)
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("subject contract exit %d", code)
	}
	base := filepath.Join(dir, "__screens__", "linux-x11-320x240", "subject")
	verifyPixel(t, filepath.Join(base, "secondary.png"), color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255})
	verifyPixel(t, filepath.Join(base, "secondary-input.png"), color.RGBA{R: 0x29, G: 0x80, B: 0xb9, A: 255})
	// Subject shots have the app.size dimensions; the selected secondary keeps its own 160x120.
	for name, want := range map[string]struct {
		size  image.Point
		pixel color.RGBA
	}{
		"main-with-second": {image.Pt(320, 240), color.RGBA{R: 0x18, G: 0x30, B: 0x46, A: 255}},
		"returned":         {image.Pt(320, 240), color.RGBA{R: 0x18, G: 0x30, B: 0x46, A: 255}},
		"main-input":       {image.Pt(320, 240), color.RGBA{R: 0xd3, G: 0x54, A: 255}},
		"remapped":         {image.Pt(320, 240), color.RGBA{R: 0xd3, G: 0x54, A: 255}},
		"secondary":        {image.Pt(160, 120), color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255}},
	} {
		// #nosec G304 -- The baseline is generated inside this test's directory.
		data, err := os.ReadFile(filepath.Join(base, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		frame, err := engine.DecodePNG(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if frame.Rect.Size() != want.size {
			t.Fatalf("%s is %v, want %v", name, frame.Rect.Size(), want.size)
		}
		// The bottom-right pixel lies outside the 160x120 secondary when the subject is captured.
		if got := frame.RGBAAt(want.size.X-1, want.size.Y-1); got != want.pixel {
			t.Fatalf("%s corner pixel %v want %v; the captured client changed", name, got, want.pixel)
		}
	}
	// #nosec G304 -- The report is generated inside this test's directory.
	data, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var results []engine.Result
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatal(err)
	}
	steps := results[0].Steps
	subject := steps[0].AfterState["captured_window"]
	for _, step := range steps {
		if step.AfterState["subject_window"] != subject {
			t.Fatal("subject replaced after mapping, focusing or unmapping a client")
		}
		selected := step.AfterState["captured_window"]
		if (selected != subject) != (step.Step.Window == "active") {
			t.Fatalf("window selection leaked or ignored: %+v", step.Step)
		}
	}
}

// TestHeadlessSubjectWrapped checks that the subject follows its window into the
// top-level the window manager manages. Tk creates every toplevel as a child of
// the root and later moves it into a wrapper; on CI kago picked the inner window,
// which labwc never activates, and keyboard input timed out.
func TestHeadlessSubjectWrapped(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "wrapped.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], timeout: 5s, env: {KAGO_WRAP: '1'}}\nsettling: {stable_for: 600ms, timeout: 15s}\nscenarios: [{name: wrapped, steps: [{key: x}, {shot: typed}]}]\n", app)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("wrapped subject exit %d", code)
	}
	verifyPixel(t, filepath.Join(dir, "__screens__", "linux-x11-320x240", "wrapped", "typed.png"), color.RGBA{R: 0xd3, G: 0x54, A: 255})
	// #nosec G304 -- The report was generated in the test-owned directory.
	data, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var results []engine.Result
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatal(err)
	}
	if title := results[0].Steps[1].AfterState["captured_window_title"]; title != "kago wrapper" {
		t.Fatalf("captured window %q, want the wrapper", title)
	}
}

// TestHeadlessActiveWhileSubjectHidden checks that window: active selects the
// focused second client while the subject is unmapped, instead of waiting for
// the subject to map again.
func TestHeadlessActiveWhileSubjectHidden(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "hidden.kago.yaml")
	// F7 maps a second client, F10 to it unmaps the subject, and Escape to it
	// closes it and maps the subject again.
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], timeout: 5s}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios:\n  - name: hidden\n    steps:\n      - key: f7\n      - key: f10\n        window: active\n      - shot: wizard\n        window: active\n      - key: esc\n        window: active\n      - shot: back\n", app)
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("active window while the subject is hidden: exit %d", code)
	}
	base := filepath.Join(dir, "__screens__", "linux-x11-320x240", "hidden")
	verifyPixel(t, filepath.Join(base, "wizard.png"), color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255})
	verifyPixel(t, filepath.Join(base, "back.png"), color.RGBA{R: 0x18, G: 0x30, B: 0x46, A: 255})
}

// TestHeadlessFenceReachesTheFocusedHelper checks that the input fence waits
// for the client that received the key: a dialog of a helper process,
// transient for the subject, that handles the key slowly while the subject
// answers at once.
func TestHeadlessFenceReachesTheFocusedHelper(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "helper.kago.yaml")
	// F11 starts the helper; its dialog turns blue 1.2s after a key.
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], timeout: 10s}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios:\n  - name: helper\n    steps:\n      - key: f11\n      - shot: dialog\n        window: active\n      - key: x\n      - shot: typed\n        window: active\n", app)
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("helper dialog exit %d", code)
	}
	base := filepath.Join(dir, "__screens__", "linux-x11-320x240", "helper")
	verifyPixel(t, filepath.Join(base, "dialog.png"), color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255})
	verifyPixel(t, filepath.Join(base, "typed.png"), color.RGBA{R: 0x29, G: 0x80, B: 0xb9, A: 255})
}

func TestHeadlessSelectedWindowBounds(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "bounds.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240]}\nsettling: {stable_for: 600ms, timeout: 15s}\nscenarios:\n  - name: bounds\n    steps:\n      - key: f7\n      - click: [300, 200]\n        window: active\n", app)
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := invoke(t, path, filepath.Join(dir, "trace")); code != 4 {
		t.Fatalf("bounds exit %d", code)
	}
	// #nosec G304 -- The report is generated inside this test's directory.
	data, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("outside selected client 160x120")) {
		t.Fatalf("missing native client bounds error: %s", data)
	}
}

func TestHeadlessARGBAndBlankCapture(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	for _, blank := range []bool{false, true} {
		dir := t.TempDir()
		retainFailure(t, dir)
		path := filepath.Join(dir, "argb.kago.yaml")
		env := "KAGO_ARGB: '1', KAGO_READY: '${workdir}/ready'"
		if blank {
			env += ", KAGO_BLANK: '1'"
		}
		source := fmt.Sprintf("version: '1'\napp:\n  command: %q\n  size: [320, 240]\n  timeout: 45s\n  env: {%s}\n  ready: {file: ready, equals: idle, stable_for: 40ms, timeout: 10s}\nsettling: {timeout: 3s}\nscenarios:\n  - name: argb\n    steps:\n      - shot: initial\n      - key: x\n      - shot: changed\n", app, env)
		// #nosec G703 -- The fixture is written inside the test-owned temporary directory.
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		want := 0
		if blank {
			want = 4
		}
		if code := approve(t, path, filepath.Join(dir, "trace")); code != want {
			t.Fatalf("ARGB blank=%t exit %d", blank, code)
		}
		base := filepath.Join(dir, "__screens__", "linux-x11-320x240", "argb")
		if blank {
			if _, err := os.Stat(filepath.Join(base, "initial.png")); !os.IsNotExist(err) {
				t.Fatal("uniform ARGB frame approved", err)
			}
			continue
		}
		verifyPixel(t, filepath.Join(base, "initial.png"), color.RGBA{R: 0x18, G: 0x30, B: 0x46, A: 255})
		verifyPixel(t, filepath.Join(base, "changed.png"), color.RGBA{R: 0xd3, G: 0x54, A: 255})
		if code := invoke(t, path, filepath.Join(dir, "check")); code != 0 {
			t.Fatalf("ARGB comparison exit %d", code)
		}
	}
}

func TestHeadlessPointerOnlyAndTitleSelection(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	for _, mode := range []string{"KAGO_NO_FOCUS", "KAGO_DECOY", "KAGO_DECOY_ABOVE"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			retainFailure(t, dir)
			receipt := filepath.Join(dir, "events")
			path := filepath.Join(dir, "pointer.kago.yaml")
			source := fmt.Sprintf("version: '1'\napp:\n  command: %q\n  window_title: '^kago main$'\n  size: [320, 240]\n  env: {%s: '1', KAGO_POINTER_EVENTS: %q}\nscenarios:\n  - name: pointer\n    steps:\n      - click: [100, 100]\n      - shot: clicked\n      - drag: [20, 80, 200, 160]\n      - shot: dragged\n", app, mode, receipt)
			// #nosec G703 -- The spec is written inside the test-owned directory.
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
				t.Fatalf("%s exit %d", mode, code)
			}
			base := filepath.Join(dir, "__screens__", "linux-x11-320x240", "pointer")
			verifyPixel(t, filepath.Join(base, "clicked.png"), color.RGBA{R: 0x29, G: 0x80, B: 0xb9, A: 255})
			// #nosec G304 -- The application writes this test's receipt file.
			data, err := os.ReadFile(receipt)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != "press 100 100\nrelease 100 100\npress 20 80\nrelease 200 160\n" {
				t.Fatalf("pointer order or coordinates: %s", data)
			}
		})
	}
}

func TestHeadlessMinimumSize(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	// "1" sets the minimum before mapping; "late" sets it after the first frame, as GTK does.
	for _, mode := range []string{"1", "late"} {
		t.Run(mode, func(t *testing.T) { verifyMinimumSize(t, app, mode) })
	}
}

func verifyMinimumSize(t *testing.T, app, mode string) {
	t.Helper()
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "minimum.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], timeout: 60s, env: {KAGO_MIN_SIZE: %q}}\nscenarios: [{name: minimum, steps: [{shot: refused}]}]\n", app, mode)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 4 {
		t.Fatalf("minimum size exit %d", code)
	}
	if time.Since(started) >= 30*time.Second {
		t.Fatal("known impossible size waited for a timeout")
	}
	// #nosec G304 -- This report was generated in the test-owned directory.
	report, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"KGO4005", "320x240", "400x300", "WM_NORMAL_HINTS", "app.size", "[400, 300]"} {
		if !bytes.Contains(report, []byte(want)) {
			t.Fatalf("missing %q: %s", want, report)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "__screens__")); !os.IsNotExist(err) {
		t.Fatal("refused size approved", err)
	}
}

func TestHeadlessCaptureActualSize(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session, err := linux.New(ctx, 320, 240)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := session.Launch(ctx, driver.App{Command: app, Env: map[string]string{"KAGO_ARGB": "1"}}); err != nil {
		t.Fatal(err)
	}
	if err := session.Input(ctx, driver.Input{Kind: driver.Key, Text: "f9"}); err != nil {
		t.Fatal(err)
	}
	for {
		frame, err := session.Capture(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if frame.Rect.Dx() == 400 && frame.Rect.Dy() == 300 && !engine.BlankFrame(frame) {
			want := color.RGBA{R: 0x18, G: 0x30, B: 0x46, A: 255}
			if pixel := frame.RGBAAt(399, 299); pixel != want {
				t.Fatalf("off-output pixel %v want %v", pixel, want)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("actual frame never captured: bounds=%v blank=%t", frame.Bounds(), engine.BlankFrame(frame))
		case <-session.Changes():
		}
	}
}

// TestHeadlessTransientDialog checks that input to the subject leaves its open
// dialog in front: keys reach the focused dialog and a click outside it reaches
// the subject without waiting for the subject to rise above its own dialog.
func TestHeadlessTransientDialog(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "transient.kago.yaml")
	source := fmt.Sprintf(`version: '1'
app: {command: %q, size: [320, 240], timeout: 20s}
settling: {stable_for: 400ms, timeout: 15s}
scenarios:
  - name: transient
    steps:
      # Select the dialog without settling first: window: active must wait for activation.
      - key: f6
        after_input: false
      - wait: {stable_for: 300ms, timeout: 10s}
        window: active
      - shot: dialog
        window: active
      - key: x
      - shot: dialog-typed
        window: active
      - shot: subject-after-key
      - click: [300, 220]
      - shot: subject-clicked
`, app)
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("transient dialog exit %d", code)
	}
	base := filepath.Join(dir, "__screens__", "linux-x11-320x240", "transient")
	verifyPixel(t, filepath.Join(base, "dialog.png"), color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255})
	verifyPixel(t, filepath.Join(base, "dialog-typed.png"), color.RGBA{R: 0x29, G: 0x80, B: 0xb9, A: 255})
	// #nosec G304 -- The baselines are generated inside this test's directory.
	for name, want := range map[string]color.RGBA{"subject-after-key": {R: 0x18, G: 0x30, B: 0x46, A: 255}, "subject-clicked": {R: 0x29, G: 0x80, B: 0xb9, A: 255}} {
		data, err := os.ReadFile(filepath.Join(base, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		frame, err := engine.DecodePNG(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		// (300, 220) lies outside the dialog at (60, 60, 160x120).
		if got := frame.RGBAAt(300, 220); got != want {
			t.Fatalf("%s subject pixel %v want %v", name, got, want)
		}
	}
}

// TestHeadlessApplicationExit checks that a vanished application fails the run
// promptly instead of waiting for app.timeout: at launch, and mid-scenario with
// --debug-steps tracing driver state.
func TestHeadlessApplicationExit(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	for name, suite := range map[string]string{
		"launch":   "app: {command: %q, size: [320, 240], timeout: 60s, env: {KAGO_EXIT: '3'}}\nscenarios: [{name: exit, steps: [{shot: never}]}]\n",
		"scenario": "app: {command: %q, size: [320, 240], timeout: 60s}\nscenarios: [{name: exit, steps: [{key: q}, {key: x}, {shot: never}]}]\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			retainFailure(t, dir)
			path := filepath.Join(dir, "exit.kago.yaml")
			// #nosec G703 -- The fixture is written inside the test-owned directory.
			if err := os.WriteFile(path, []byte(fmt.Sprintf("version: '1'\n"+suite, app)), 0600); err != nil {
				t.Fatal(err)
			}
			started := time.Now()
			if code := approve(t, path, filepath.Join(dir, "trace")); code != 4 {
				t.Fatalf("exit %d", code)
			}
			if elapsed := time.Since(started); elapsed > 20*time.Second {
				t.Fatalf("a vanished application took %s to fail", elapsed)
			}
			// #nosec G304 -- The report was generated in the test-owned directory.
			report, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(report, []byte("application exited")) {
				t.Fatalf("missing exit diagnosis: %s", report)
			}
		})
	}
}

// TestHeadlessSelfResize checks that a subject that resized itself away from
// app.size is never approved under the app.size directory.
func TestHeadlessSelfResize(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "resize.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240]}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios: [{name: resize, steps: [{key: f9}, {shot: resized}]}]\n", app)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 4 {
		t.Fatalf("self resize exit %d", code)
	}
	// #nosec G304 -- The report was generated in the test-owned directory.
	report, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"KGO4005", "400x300", "320x240", "resized itself"} {
		if !bytes.Contains(report, []byte(want)) {
			t.Fatalf("missing %q: %s", want, report)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "__screens__")); !os.IsNotExist(err) {
		t.Fatal("resized subject approved", err)
	}
}

// TestHeadlessFullSizeSecondWindow checks that a second top-level mapped at the
// output size keeps that size: the compositor must not fit it to the output
// together with server-side decorations (Qt, egui and Swing windows after a
// splash came out 1022x740 or 1014x738 at app.size 1024x768).
func TestHeadlessFullSizeSecondWindow(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "full.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], env: {KAGO_SECONDARY_FULL: '1'}}\nsettling: {stable_for: 400ms, timeout: 15s}\nscenarios: [{name: full, steps: [{key: f7}, {shot: second, window: active}]}]\n", app)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("full-size second window exit %d", code)
	}
	// #nosec G304 -- The image was approved inside the test-owned directory.
	file, err := os.Open(filepath.Join(dir, "__screens__", "linux-x11-320x240", "full", "second.png"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})
	config, err := png.DecodeConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	if config.Width != 320 || config.Height != 240 {
		t.Fatalf("second window captured at %dx%d, want 320x240", config.Width, config.Height)
	}
}

// TestHeadlessActiveWithoutSecondClient checks that window: active, when no
// client other than the subject becomes active, names the mapped clients.
func TestHeadlessActiveWithoutSecondClient(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "alone.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], timeout: 2s}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios: [{name: alone, steps: [{key: x}, {shot: missing, window: active}]}]\n", app)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 4 {
		t.Fatalf("lone subject exit %d", code)
	}
	// #nosec G304 -- The report was generated in the test-owned directory.
	report, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"window: active found no active application client", "subject=", `normal \"kago main\"`} {
		if !bytes.Contains(report, []byte(want)) {
			t.Fatalf("missing %q: %s", want, report)
		}
	}
}

// TestHeadlessBusyApplicationReadsInputLate checks that the wait after input
// starts once the application has read and handled the input. The test client
// stays busy for 1.2 s after b, longer than the 300 ms quiet interval, as GNOME
// Text Editor and wxPython were on CI when a click reached them after the shot.
// Qt 6 answers _NET_WM_PING with StructureNotify on the root window, which
// kago must select as well. GDK answers a ping while reading the queued X
// events, before it handles the events read with it, and reads again only
// once it handled them all; there the slow key y is still being handled when
// the first answer arrives.
func TestHeadlessBusyApplicationReadsInputLate(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	for _, test := range []struct{ name, env, key string }{
		{"events in order", "KAGO_QT_PONG: '0'", "x"},
		{"Qt answer", "KAGO_QT_PONG: '1'", "x"},
		{"GDK queue", "KAGO_GDK_QUEUE: '1'", "y"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			retainFailure(t, dir)
			path := filepath.Join(dir, "busy.kago.yaml")
			source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], env: {%s}}\nsettling: {stable_for: 300ms, timeout: 5s}\nscenarios: [{name: busy, steps: [{key: b, after_input: false}, {key: %s}, {shot: typed}]}]\n", app, test.env, test.key)
			// #nosec G703 -- The fixture is written inside the test-owned directory.
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
				t.Fatalf("busy application exit %d", code)
			}
			verifyPixel(t, filepath.Join(dir, "__screens__", "linux-x11-320x240", "busy", "typed.png"), color.RGBA{R: 0xd3, G: 0x54, A: 255})
		})
	}
}

// TestHeadlessSettlesAfterActivationChange checks that a step whose input
// activates another client waits until the subject has read its focus change.
// The test client repaints its inactive state 800 ms after losing focus to its
// second window, longer than the 300 ms quiet interval, as wxPython and VS Code
// repainted after a dialog opened or closed on CI.
func TestHeadlessSettlesAfterActivationChange(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "backdrop.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], env: {KAGO_SLOW_BACKDROP: '1'}}\nsettling: {stable_for: 300ms, timeout: 5s}\nscenarios: [{name: backdrop, steps: [{key: f7}, {shot: inactive}]}]\n", app)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("backdrop exit %d", code)
	}
	// #nosec G304 -- The baseline was approved inside the test-owned directory.
	data, err := os.ReadFile(filepath.Join(dir, "__screens__", "linux-x11-320x240", "backdrop", "inactive.png"))
	if err != nil {
		t.Fatal(err)
	}
	frame, err := engine.DecodePNG(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// The bottom-right corner lies outside the second window.
	if got, want := frame.RGBAAt(319, 239), (color.RGBA{R: 0xee, G: 0xee, B: 0xee, A: 255}); got != want {
		t.Fatalf("subject corner %v, want the inactive %v", got, want)
	}
}

// TestHeadlessDiscoveryTimeoutDiagnostic checks that a launch whose subject
// never appears names every window the application created, so a timeout seen
// once on a loaded machine can be diagnosed from its report.
func TestHeadlessDiscoveryTimeoutDiagnostic(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "missing.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, window_title: '^nothing$', size: [320, 240], timeout: 2s}\nscenarios: [{name: missing, steps: [{shot: none}]}]\n", app)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 4 {
		t.Fatalf("missing subject exit %d", code)
	}
	// #nosec G304 -- The report was generated in the test-owned directory.
	report, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"window discovery", `window_title=\"^nothing$\"`, `normal \"kago main\" map=viewable pid=`, "_NET_CLIENT_LIST=["} {
		if !bytes.Contains(report, []byte(want)) {
			t.Fatalf("missing %q: %s", want, report)
		}
	}
	if bytes.Contains(report, []byte("candidate")) {
		t.Fatalf("a window that does not match window_title is listed as a candidate: %s", report)
	}
}

// TestHeadlessUnshownClientMappedAgain checks that a step waits for the
// compositor to show every viewable client and maps one again that it never
// showed: labwc maps an Xwayland client only on a commit after pairing its
// surface, and on CI a dialog and a second window had their only commit
// before the pairing, so window: active found nothing and a subject shot
// missed the window. The test client commits nothing until it is exposed
// again.
func TestHeadlessUnshownClientMappedAgain(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "unshown.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], timeout: 10s, env: {KAGO_SECONDARY_UNPAINTED: '1'}}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios: [{name: unshown, steps: [{key: f7, after_input: false}, {shot: main}, {shot: second, window: active}]}]\n", app)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("unshown second window exit %d", code)
	}
	green := color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255}
	base := filepath.Join(dir, "__screens__", "linux-x11-320x240", "unshown")
	verifyPixel(t, filepath.Join(base, "main.png"), green)
	verifyPixel(t, filepath.Join(base, "second.png"), green)
}

// TestHeadlessOverrideRedirectNotAwaited checks that an override-redirect popup
// does not hold a step until kago gives up on it: the window manager does not
// manage such windows, and a Tk popup menu that wlroots never listed lost its
// input grab when kago mapped it again.
func TestHeadlessOverrideRedirectNotAwaited(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "popup.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240]}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios: [{name: popup, steps: [{key: p}, {shot: open}, {shot: again}]}]\n", app)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("popup exit %d", code)
	}
	// #nosec G304 -- The report was written inside the test-owned artifact directory.
	data, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var results []engine.Result
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatal(err)
	}
	for _, step := range results[0].Steps[1:] {
		if step.Duration >= time.Second {
			t.Fatalf("shot %s took %s with the popup open", step.Step.Shot.Name, step.Duration)
		}
	}
}

// TestHeadlessActiveShotAwaitsPaint checks that a shot of a client selected
// with window: active waits for its first non-uniform frame instead of
// capturing the background it maps with (VS Code's file chooser on CI).
func TestHeadlessActiveShotAwaitsPaint(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "late.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], env: {KAGO_SECONDARY_LATE: '1'}}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios: [{name: late, steps: [{key: f7, after_input: false}, {shot: second, window: active}]}]\n", app)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("late-painted second window exit %d", code)
	}
	// #nosec G304 -- The image was approved inside the test-owned directory.
	f, err := os.Open(filepath.Join(dir, "__screens__", "linux-x11-320x240", "late", "second.png"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	img, err := engine.DecodePNG(f)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := img.RGBAAt(20, 15), (color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 255}); got != want {
		t.Fatalf("second window mark = %v want %v", got, want)
	}
}

func fixture(dir, app, name string) (string, error) {
	// #nosec G304 -- The caller selects a repository integration fixture.
	data, err := os.ReadFile(filepath.Join("../../../e2e", name+".kago.yaml"))
	if err != nil {
		return "", err
	}
	source := strings.Replace(string(data), "command: kago-testapp", "command: "+app, 1)
	path := filepath.Join(dir, name+".kago.yaml")
	// #nosec G703 -- Paths are fixtures and artifacts inside the test-owned temporary directory.
	return path, os.WriteFile(path, []byte(source), 0600)
}

// TestHeadlessBorderRemovedAfterPresent checks a client that, like xeyes,
// keeps the default one-pixel X11 border, shows its frame with a Present flip
// and paints again only on exposure. XWayland places the flipped pixmap at the
// border's origin, and when the window manager removes the border right after
// the client mapped, the frame stays shifted by one pixel, or in a few launches
// turns black, until the client paints again. The test application fills its
// whole frame, so every corner shows the fill only when the frame is in place.
func TestHeadlessBorderRemovedAfterPresent(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	want := color.RGBA{R: 0x18, G: 0x30, B: 0x46, A: 255}
	for launch := range 3 {
		frame := presentedFrame(t, app)
		for _, corner := range []image.Point{{0, 0}, {319, 0}, {0, 239}, {319, 239}} {
			if pixel := frame.RGBAAt(corner.X, corner.Y); pixel != want {
				t.Fatalf("launch %d: pixel %v at %v, want %v: the presented frame is not in place", launch, pixel, corner, want)
			}
		}
	}
}

// presentedFrame launches app with a border and Present and returns the frame
// shown once the window has been quiet for half a second. The frame goes wrong
// only after the window manager removed the border, so an early frame proves
// nothing.
func presentedFrame(t *testing.T, app string) *image.RGBA {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session, err := linux.New(ctx, 320, 240)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := session.Launch(ctx, driver.App{Command: app, Env: map[string]string{"KAGO_BORDER": "1"}}); err != nil {
		t.Fatal(err)
	}
	quiet := time.NewTimer(500 * time.Millisecond)
	defer quiet.Stop()
	for waiting := true; waiting; {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-session.Changes():
			quiet.Reset(500 * time.Millisecond)
		case <-quiet.C:
			waiting = false
		}
	}
	frame, err := session.Capture(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

// TestHeadlessStop ends the test application the ways a scenario can: it
// closes on WM_DELETE_WINDOW, it ignores the request or never accepts it and
// is signaled with a note, it exits after creating the app.quit file, and a
// quit file it ignores fails the scenario.
func TestHeadlessStop(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	for name, test := range map[string]struct {
		app, forced string
		code        int
	}{
		"delete":      {app: "env: {}"},
		"ignored":     {app: "env: {KAGO_DELETE: ignore}", forced: "did not exit within 1s after WM_DELETE_WINDOW; kago sent SIGTERM"},
		"unsupported": {app: "env: {KAGO_DELETE: none}", forced: "no application window accepts WM_DELETE_WINDOW; kago sent SIGTERM"},
		"quit":        {app: "env: {KAGO_DELETE: none, KAGO_QUIT: '${workdir}/busy.quit'}, quit: {file: busy.quit, timeout: 5s}"},
		"quit-missed": {app: "env: {KAGO_DELETE: none}, quit: {file: busy.quit, timeout: 500ms}", forced: "did not exit within 500ms after kago created", code: 4},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			retainFailure(t, dir)
			path := filepath.Join(dir, "stop.kago.yaml")
			source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], %s}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios: [{name: stop, steps: [{key: x}]}]\n", app, test.app)
			// #nosec G703 -- The fixture is written inside the test-owned temporary directory.
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			artifacts := filepath.Join(dir, "trace")
			if code := invoke(t, path, artifacts); code != test.code {
				t.Fatalf("exit %d, want %d", code, test.code)
			}
			// #nosec G304 -- The report lies in the test-owned temporary directory.
			data, err := os.ReadFile(filepath.Join(artifacts, "report.json"))
			if err != nil {
				t.Fatal(err)
			}
			var results []engine.Result
			if err := json.Unmarshal(data, &results); err != nil {
				t.Fatal(err)
			}
			if got := results[0].Forced; test.forced == "" && got != "" || !strings.Contains(got, test.forced) {
				t.Fatalf("forced stop %q, want %q", got, test.forced)
			}
		})
	}
}
