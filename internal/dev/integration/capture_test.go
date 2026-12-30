//go:build e2e && linux

package integration

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/linux"
	"github.com/nao1215/kago/internal/engine"
	"github.com/nao1215/kago/internal/gui"
)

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
		source := fmt.Sprintf("version: '1'\napp:\n  command: %q\n  size: [320, 240]\n  timeout: 45s\n  env: {%s}\n  idle: {file: ready, equals: idle, stable_for: 40ms, timeout: 10s}\nsettling: {timeout: 3s}\nscenarios:\n  - name: argb\n    steps:\n      - shot: initial\n      - key: x\n      - shot: changed\n", app, env)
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
		base := filepath.Join(dir, "__screens__", screens, "argb")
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
	if err := session.Input(ctx, gui.Input{Kind: gui.Key, Text: "f9"}); err != nil {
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
