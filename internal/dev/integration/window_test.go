//go:build e2e && (linux || windows || darwin)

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
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/engine"
	"github.com/nao1215/kago/internal/frame"
	"github.com/nao1215/kago/internal/gui"
)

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
	base := filepath.Join(dir, "__screens__", screens, "subject")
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
		screen, err := frame.DecodePNG(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if screen.Rect.Size() != want.size {
			t.Fatalf("%s is %v, want %v", name, screen.Rect.Size(), want.size)
		}
		// The bottom-right pixel lies outside the 160x120 secondary when the
		// subject is captured. macOS rounds a window's corners, which are
		// transparent in its capture, so the pixel moves inside them there.
		inset := map[string]int{"macos": 20}[display]
		if got := screen.RGBAAt(want.size.X-1-inset, want.size.Y-1-inset); got != want.pixel {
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
	verifyPixel(t, filepath.Join(dir, "__screens__", screens, "wrapped", "typed.png"), color.RGBA{R: 0xd3, G: 0x54, A: 255})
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
	// F7 maps a second client, F10 to it unmaps the subject, and Escape to it
	// closes it and maps the subject again.
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], timeout: 5s}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios:\n  - name: hidden\n    steps:\n      - key: f7\n      - key: f10\n        window: active\n      - shot: wizard\n        window: active\n      - key: esc\n        window: active\n      - shot: back\n", app)
	approvePixels(t, "hidden", source, map[string]color.RGBA{"wizard": {R: 0x27, G: 0xae, B: 0x60, A: 255}, "back": {R: 0x18, G: 0x30, B: 0x46, A: 255}})
}

// TestHeadlessInputThatHidesTheSubject checks that a key whose handling
// replaces the subject with a wizard does not wait for the hidden subject to
// record its trace, so the next step selects the wizard.
func TestHeadlessInputThatHidesTheSubject(t *testing.T) {
	// sway destroys a hidden window's container, so a window that appears
	// while the subject is hidden replaces it.
	skipOn(t, "wayland", "the Wayland driver cannot tell a hidden subject from a closed one")
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	// F12 maps a second client and unmaps the subject; Escape to the second
	// client closes it and maps the subject again.
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], timeout: 5s}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios:\n  - name: replaced\n    steps:\n      - key: f12\n        after_input: false\n      - shot: wizard\n        window: active\n      - key: esc\n        window: active\n      - shot: back\n", app)
	approvePixels(t, "replaced", source, map[string]color.RGBA{"wizard": {R: 0x27, G: 0xae, B: 0x60, A: 255}, "back": {R: 0x18, G: 0x30, B: 0x46, A: 255}})
}

// TestHeadlessFenceReachesTheFocusedHelper checks that the input fence waits
// for the client that received the key: a dialog of a helper process,
// transient for the subject, that handles the key slowly while the subject
// answers at once.
func TestHeadlessFenceReachesTheFocusedHelper(t *testing.T) {
	skipOn(t, "wayland", "keys to the subject reach a transient of it only under X11")
	skipOn(t, "windows", "the Win32 test client starts no helper process")
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	// F11 starts the helper; its dialog turns blue 1.2s after a key.
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], timeout: 10s}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios:\n  - name: helper\n    steps:\n      - key: f11\n      - shot: dialog\n        window: active\n      - key: x\n      - shot: typed\n        window: active\n", app)
	approvePixels(t, "helper", source, map[string]color.RGBA{"dialog": {R: 0x27, G: 0xae, B: 0x60, A: 255}, "typed": {R: 0x29, G: 0x80, B: 0xb9, A: 255}})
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

func TestHeadlessPointerOnlyAndTitleSelection(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	// KAGO_BATCHED_POINTER=frame handles the pointer events of one frame
	// together and ignores the moves of the frame that ends a drag, as egui
	// does: the drag must still release where it ends.
	for _, mode := range []string{"KAGO_NO_FOCUS=1", "KAGO_DECOY=1", "KAGO_DECOY_ABOVE=1", "KAGO_BATCHED_POINTER=frame"} {
		name, value, _ := strings.Cut(mode, "=")
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			retainFailure(t, dir)
			receipt := filepath.Join(dir, "events")
			path := filepath.Join(dir, "pointer.kago.yaml")
			source := fmt.Sprintf("version: '1'\napp:\n  command: %q\n  window_title: '^kago main$'\n  size: [320, 240]\n  env: {%s: '%s', KAGO_POINTER_EVENTS: %q}\nscenarios:\n  - name: pointer\n    steps:\n      - click: [100, 100]\n      - shot: clicked\n      - drag: [20, 80, 200, 160]\n      - shot: dragged\n", app, name, value, receipt)
			// #nosec G703 -- The spec is written inside the test-owned directory.
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
				t.Fatalf("%s exit %d", name, code)
			}
			base := filepath.Join(dir, "__screens__", screens, "pointer")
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
      - wait: {pixels: unchanged, stable_for: 300ms, timeout: 10s}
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
	base := filepath.Join(dir, "__screens__", screens, "transient")
	verifyPixel(t, filepath.Join(base, "dialog.png"), color.RGBA{R: 0x27, G: 0xae, B: 0x60, A: 255})
	verifyPixel(t, filepath.Join(base, "dialog-typed.png"), color.RGBA{R: 0x29, G: 0x80, B: 0xb9, A: 255})
	// #nosec G304 -- The baselines are generated inside this test's directory.
	for name, want := range map[string]color.RGBA{"subject-after-key": {R: 0x18, G: 0x30, B: 0x46, A: 255}, "subject-clicked": {R: 0x29, G: 0x80, B: 0xb9, A: 255}} {
		data, err := os.ReadFile(filepath.Join(base, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		screen, err := frame.DecodePNG(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		// (300, 220) lies outside the dialog at (60, 60, 160x120).
		if got := screen.RGBAAt(300, 220); got != want {
			t.Fatalf("%s subject pixel %v want %v", name, got, want)
		}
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
	file, err := os.Open(filepath.Join(dir, "__screens__", screens, "full", "second.png"))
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
	base := filepath.Join(dir, "__screens__", screens, "unshown")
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
	f, err := os.Open(filepath.Join(dir, "__screens__", screens, "late", "second.png"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	img, err := frame.DecodePNG(f)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := img.RGBAAt(20, 15), (color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 255}); got != want {
		t.Fatalf("second window mark = %v want %v", got, want)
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
	data, err := os.ReadFile(filepath.Join(dir, "__screens__", screens, "backdrop", "inactive.png"))
	if err != nil {
		t.Fatal(err)
	}
	screen, err := frame.DecodePNG(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// The bottom-right corner lies outside the second window.
	if got, want := screen.RGBAAt(319, 239), (color.RGBA{R: 0xee, G: 0xee, B: 0xee, A: 255}); got != want {
		t.Fatalf("subject corner %v, want the inactive %v", got, want)
	}
}

// approvePixels approves the spec source as name.kago.yaml in a new test
// directory and checks the pixel at (100, 100) of each approved image of
// scenario name.
func approvePixels(t *testing.T, name, source string, want map[string]color.RGBA) {
	t.Helper()
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, name+".kago.yaml")
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("%s exit %d", name, code)
	}
	for image, pixel := range want {
		verifyPixel(t, filepath.Join(dir, "__screens__", screens, name, image+".png"), pixel)
	}
}

// input sends each action and waits until the client read it.
func input(t *testing.T, ctx context.Context, session driver.Driver, actions ...gui.Input) {
	t.Helper()
	for _, in := range actions {
		if err := session.Input(ctx, in); err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
		if err := session.AwaitInputRead(ctx); err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
	}
}

// awaitLog waits until the client's log at path holds a line for which
// done holds, and returns the lines. The client writes after it read the
// input, so the log can lag AwaitInputRead.
func awaitLog(t *testing.T, ctx context.Context, path string, done func(line string) bool) []string {
	t.Helper()
	for {
		// #nosec G304 -- The log is written inside the test-owned directory.
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		for _, line := range lines {
			if done(line) {
				return lines
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the client log never held the awaited line: %q", data)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// gridColor is the colour the test client paints at (x, y) with KAGO_GRID.
func gridColor(x, y int) [3]byte {
	// #nosec G115 -- Each channel keeps the low byte on purpose, as the client does.
	return [3]byte{byte(x), byte(y), byte((x>>8)&0xf | (y>>8)&0xf<<4)}
}

// gridMismatch returns the first pixel of frame that differs from the grid
// at the same window coordinate, or "" when every pixel matches. Pixels for
// which skip holds are not compared; skip may be nil.
func gridMismatch(screen *image.RGBA, skip func(x, y int) bool) string {
	for y := range screen.Rect.Dy() {
		for x := range screen.Rect.Dx() {
			if skip != nil && skip(x, y) {
				continue
			}
			got := screen.RGBAAt(x, y)
			if want := gridColor(x, y); [3]byte{got.R, got.G, got.B} != want {
				return fmt.Sprintf("(%d, %d) is %v, want %v", x, y, got, want)
			}
		}
	}
	return ""
}

// TestHeadlessApplicationStartsUnderTheParkedPointer checks that the
// application starts with the pointer in the bottom-right corner of the
// display. The X server starts the pointer at the centre, where rosier
// showed a hover on the tile below it, and gpui once kept that hover
// through kago's first moves.
func TestHeadlessApplicationStartsUnderTheParkedPointer(t *testing.T) {
	skipOn(t, "wayland", "sway's cursor is not an X pointer")
	skipOn(t, "windows", "the Win32 test client has no motion log")
	skipOn(t, "macos", "the Cocoa test client has no motion log")
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	motions := filepath.Join(dir, "motions")
	path := filepath.Join(dir, "pointer.kago.yaml")
	source := fmt.Sprintf(`version: '1'
app:
  command: %q
  size: [320, 240]
  env: {KAGO_MOTION_LOG: %q}
scenarios:
  - name: pointer
    steps:
      - move: [10, 10]
`, app, motions)
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := invoke(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("pointer exit %d", code)
	}
	// #nosec G304 -- The application writes this test's receipt file.
	data, err := os.ReadFile(motions)
	if err != nil {
		t.Fatal(err)
	}
	// The client can see more than one enter as the window manager maps and
	// activates it; every event before kago's move is in the corner.
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 2 || lines[len(lines)-1] != "motion 10 10" {
		t.Fatalf("pointer events:\n%s", data)
	}
	for _, line := range lines[:len(lines)-1] {
		if !strings.HasSuffix(line, " 319 239") {
			t.Fatalf("pointer events before the move:\n%s", data)
		}
	}
}
