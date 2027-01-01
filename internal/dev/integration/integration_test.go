//go:build e2e && (linux || windows || darwin)

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/cli"
	"github.com/nao1215/kago/internal/frame"
	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/result"
)

// display names the driver the tests run: on Linux the --display from
// KAGO_E2E_DISPLAY, empty for the default, X11 (make e2e-wayland runs the
// tests that hold for both Linux drivers with it set to wayland), "windows"
// on Windows and "macos" on macOS (make e2e-windows and make e2e-macos run
// the tests that hold there).
var display = func() string {
	switch runtime.GOOS {
	case "windows":
		return "windows"
	case "darwin":
		return "macos"
	}
	return os.Getenv("KAGO_E2E_DISPLAY")
}()

// screens is the directory of the 320x240 approved images under display.
var screens = map[string]string{"": "linux-x11-320x240", "wayland": "linux-wayland-320x240", "windows": "windows-320x240", "macos": "macos-320x240"}[display]

// closeRequest is the close request the driver of display sends.
var closeRequest = map[string]string{"": "WM_DELETE_WINDOW", "wayland": "xdg_toplevel.close", "windows": "WM_CLOSE", "macos": "AXPress of the close button"}[display]

// terminated names how the driver of display ends an application that
// outlived its close request.
var terminated = map[string]string{"": "SIGTERM", "wayland": "SIGTERM", "windows": "TerminateJobObject", "macos": "SIGTERM"}[display]

// skipOn skips a case under the driver named, "wayland", "windows" or "macos", for
// the reason given: a behavior its test client has no counterpart for, or
// a limit of that driver.
func skipOn(t *testing.T, driver, reason string) {
	t.Helper()
	if display == driver {
		t.Skip(reason)
	}
}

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
	args := append(command, "--debug-steps", "--parallel", "2", "--artifacts-dir", artifacts)
	switch display {
	case "wayland":
		// One compositor at a time: a sway session is heavier than labwc.
		args = append(args, "--display", display, "--parallel", "1")
	case "windows", "macos":
		// One desktop: these drivers run one scenario at a time.
		args = append(args, "--parallel", "1")
	}
	args = append(args, extra...)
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
	// The approval keeps its own trace: when a repeat fails, the approved
	// image can be the wrong one (on sway, once, a shot of an animation's
	// first frame), and the repeats' traces would overwrite how it was taken.
	if code := approve(t, path, filepath.Join(dir, "trace-approve")); code != 0 {
		if _, err := os.Stat(filepath.Join(dir, "__screens__", screens, "input", "key.png")); err == nil {
			t.Run("input-pixels", func(t *testing.T) { verifyPixels(t, filepath.Join(dir, "__screens__", screens, "input")) })
		}
		t.Fatalf("approval exit %d", code)
	}
	// The approved images first, so that a wrong one fails as the approval's
	// fault and not as a difference in the repeats.
	verifyPixels(t, filepath.Join(dir, "__screens__", screens, "input"))
	for range 2 {
		if code := invoke(t, path, artifacts); code != 0 {
			t.Fatalf("repeat exit %d", code)
		}
	}
	verifyTrace(t, artifacts)
	verifyPopup(t, filepath.Join(dir, "__screens__", screens, "popup", "open.png"))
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
		// Only the masks scenario presses m.
		if code := invoke(t, path, artifacts, "--run", "^masks$"); code != 0 {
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
		// The first x is the input scenario's.
		if code := invoke(t, path, artifacts, "--run", "^input$"); code != 1 {
			t.Fatalf("changed output exit %d", code)
		}
		for _, suffix := range []string{"actual", "approved", "diff"} {
			if _, err := os.Stat(filepath.Join(artifacts, "input", "key-"+suffix+".png")); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("extra-baseline", func(t *testing.T) {
		extra := filepath.Join(dir, "__screens__", screens, "parallel", "extra.png")
		if err := os.WriteFile(extra, []byte("unused"), 0600); err != nil {
			t.Fatal(err)
		}
		// A scenario checks only its own directory of approved images.
		if code := invoke(t, path, artifacts, "--run", "^parallel$"); code != 1 {
			t.Fatalf("extra baseline exit %d", code)
		}
		if code := approve(t, path, artifacts, "--run", "^parallel$"); code != 0 {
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
	img, err := frame.DecodePNG(f)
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
	verifyPixel(t, filepath.Join(dir, "__screens__", screens, "animation", "finished.png"), color.RGBA{R: 0x34, G: 0x49, B: 0x5e, A: 255})
}

func verifyTrace(t *testing.T, dir string) {
	t.Helper()
	// #nosec G304 -- Paths are fixtures and artifacts inside the test-owned temporary directory.
	data, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var results []result.Result
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 5 || len(results[0].Steps) < 20 {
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

// TestHeadlessCancellation checks that kago, stopped by Ctrl-C, by kill or
// timeout (SIGTERM) or by a closed terminal (SIGHUP), cancels the running
// step, writes the report and removes the display and scenario directories.
func TestHeadlessCancellation(t *testing.T) {
	for _, signal := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(signal.String(), func(t *testing.T) { cancellation(t, signal) })
	}
}

func cancellation(t *testing.T, signal os.Signal) {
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
	if err := owned.Signal(signal); err != nil {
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
	var results []result.Result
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
	if err := os.CopyFS(filepath.Join(dir, "crossplatform"), os.DirFS("../../../e2e/crossplatform")); err != nil {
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
	// The file is read and closed at once: Windows cannot replace an open
	// file, and a later approval in the test replaces this one.
	// #nosec G304 -- This baseline belongs to the test-owned directory.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	screen, err := frame.DecodePNG(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if screen.RGBAAt(100, 100) != (color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255}) {
		t.Fatal("owned popup absent from capture")
	}
	if screen.RGBAAt(10, 100) != (color.RGBA{R: 0x18, G: 0x30, B: 0x46, A: 255}) {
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
	data, err := os.ReadFile(filepath.Join(dir, "__screens__", screens, "shaped", "open.png"))
	if err != nil {
		t.Fatal(err)
	}
	screen, err := frame.DecodePNG(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		x, y int
		want color.RGBA
	}{{100, 100, color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255}}, {140, 100, color.RGBA{R: 0x18, G: 0x30, B: 0x46, A: 255}}} {
		if got := screen.RGBAAt(check.x, check.y); got != check.want {
			t.Fatalf("pixel (%d, %d) = %v want %v", check.x, check.y, got, check.want)
		}
	}
}

func TestHeadlessWindowLifecycle(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	// KAGO_DIALOG_HIDE closes the dialog by unmapping it: the step selected
	// it with window: active and must return to the subject, not wait for
	// the hidden dialog until the timeout, as jEdit's Swing dialogs made kago
	// do.
	for _, mode := range []string{"KAGO_NO_PID", "KAGO_LAUNCH_CHILD", "KAGO_SPLASH", "KAGO_CHILD_FOCUS", "KAGO_DIALOG_HIDE"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "KAGO_DIALOG_HIDE" {
				skipOn(t, "wayland", "the Wayland test client destroys its dialog")
			}
			if mode == "KAGO_NO_PID" || mode == "KAGO_CHILD_FOCUS" {
				skipOn(t, "wayland", "X11 window properties and child windows")
				skipOn(t, "windows", "X11 window properties and child windows")
				skipOn(t, "macos", "X11 window properties and child windows")
			}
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
			base := filepath.Join(dir, "__screens__", screens, "lifecycle")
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
			var results []result.Result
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

// TestHeadlessApplicationQuitsItself checks that a scenario whose last step
// makes the application exit cleanly, as a quit shortcut does, passes: the
// final memory sample finds no process and leaves rss_end out instead of
// failing the run.
func TestHeadlessApplicationQuitsItself(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "quit.kago.yaml")
	suite := "version: '1'\napp: {command: %q, size: [320, 240], timeout: 60s}\nscenarios: [{name: quit, steps: [{shot: before}, {key: q, after_input: false}]}]\n"
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(fmt.Sprintf(suite, app)), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	// #nosec G304 -- The report was generated in the test-owned directory.
	report, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(report, []byte(`"rss_end_bytes"`)) {
		t.Fatalf("an exited application has an end RSS: %s", report)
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

// varsFile is the vars file of e2e/driver.kago.yaml, read through vars_from.
const varsFile = "displays.kago-vars.yaml"

func fixture(dir, app, name string) (string, error) {
	// #nosec G304 -- The caller selects a repository integration fixture.
	data, err := os.ReadFile(filepath.Join("../../../e2e", name+".kago.yaml"))
	if err != nil {
		return "", err
	}
	source := strings.Replace(string(data), "command: kago-testapp", "command: "+app, 1)
	// The vars file the specs name in vars_from goes beside the copy.
	vars, err := os.ReadFile(filepath.Join("../../../e2e", varsFile))
	if err != nil {
		return "", err
	}
	// #nosec G703 -- Paths are fixtures inside the test-owned temporary directory.
	if err := os.WriteFile(filepath.Join(dir, varsFile), vars, 0600); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name+".kago.yaml")
	// #nosec G703 -- Paths are fixtures and artifacts inside the test-owned temporary directory.
	return path, os.WriteFile(path, []byte(source), 0600)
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
		"ignored":     {app: "env: {KAGO_DELETE: ignore}", forced: "did not exit within 1s after " + closeRequest + "; kago sent " + terminated},
		"unsupported": {app: "env: {KAGO_DELETE: none}", forced: "no application window accepts " + closeRequest + "; kago sent " + terminated},
		"quit":        {app: "env: {KAGO_DELETE: none, KAGO_QUIT: '${workdir}/busy.quit'}, quit: {file: busy.quit, timeout: 5s}"},
		"quit-missed": {app: "env: {KAGO_DELETE: none}, quit: {file: busy.quit, timeout: 500ms}", forced: "did not exit within 500ms after kago created", code: 4},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "unsupported" {
				skipOn(t, "wayland", "every xdg_toplevel accepts xdg_toplevel.close")
				skipOn(t, "windows", "every window accepts WM_CLOSE")
			}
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
			var results []result.Result
			if err := json.Unmarshal(data, &results); err != nil {
				t.Fatal(err)
			}
			if got := results[0].Forced; test.forced == "" && got != "" || !strings.Contains(got, test.forced) {
				t.Fatalf("forced stop %q, want %q", got, test.forced)
			}
		})
	}
}

// TestHeadlessExec runs exec steps beside the application: the command gets
// the application's environment, not the desktop kago was started from, and
// one that outlives its timeout ends with every process it started.
func TestHeadlessExec(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	run := func(t *testing.T, exec string) (string, result.Result) {
		t.Helper()
		dir := t.TempDir()
		retainFailure(t, dir)
		path := filepath.Join(dir, "exec.kago.yaml")
		source := fmt.Sprintf("version: '1'\napp: {command: '%s', size: [320, 240]}\nsettling: {timeout: 15s}\nscenarios: [{name: exec, steps: [{exec: %s}]}]\n", app, exec)
		// #nosec G703 -- The fixture is written inside the test-owned temporary directory.
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		artifacts := filepath.Join(dir, "trace")
		invoke(t, path, artifacts)
		// #nosec G304 -- The report lies in the test-owned temporary directory.
		data, err := os.ReadFile(filepath.Join(artifacts, "report.json"))
		if err != nil {
			t.Fatal(err)
		}
		var results []result.Result
		if err := json.Unmarshal(data, &results); err != nil {
			t.Fatal(err)
		}
		return dir, results[0]
	}
	t.Run("environment", func(t *testing.T) {
		skipOn(t, "windows", "the application runs on the desktop kago runs on")
		skipOn(t, "macos", "the application runs on the desktop kago runs on")
		for _, name := range []string{"DISPLAY", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS", "LC_ALL", "TZ"} {
			t.Setenv(name, "kago-host")
		}
		if _, r := run(t, `{command: 'env | grep "=kago-host$" && exit 1; test "$LANG$TZ" = C.UTF-8UTC && test -n "$DISPLAY$WAYLAND_DISPLAY"', shell: true}`); r.Error != "" {
			t.Fatal(r.Error)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		command := `sh -c "sleep 3; echo late > ${specdir}/late"; true`
		if display == "windows" {
			command = `cmd /c "ping -n 4 127.0.0.1 >NUL & echo late> ${specdir}\late" & ver`
		}
		dir, r := run(t, fmt.Sprintf("{command: '%s', shell: true, timeout: 500ms}", command))
		if r.Execution || !strings.Contains(r.Error, "did not finish within 500ms") {
			t.Fatal(r)
		}
		// Longer than the child of the shell needs to write the file.
		<-time.After(4 * time.Second)
		if _, err := os.Stat(filepath.Join(dir, "late")); !os.IsNotExist(err) {
			t.Fatal("a process the command started outlived its timeout:", err)
		}
	})
}
