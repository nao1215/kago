//go:build e2e && windows

package integration

import (
	"context"
	"fmt"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/windows"
	"github.com/nao1215/kago/internal/process"
)

// windowsSession starts the Windows driver at 320x240 and launches the
// test client with env; it closes when the test ends.
func windowsSession(t *testing.T, ctx context.Context, env map[string]string) driver.Driver {
	t.Helper()
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	session, err := windows.New(ctx, 320, 240, windows.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := session.Launch(ctx, driver.App{Command: app, Env: env}); err != nil {
		t.Fatal(err)
	}
	return session
}

// keep writes frame under KAGO_E2E_ARTIFACTS, so the CI evidence shows what
// the driver captured after real input.
func keep(t *testing.T, name string, ctx context.Context, session driver.Driver) {
	t.Helper()
	frame, err := session.Capture(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv("KAGO_E2E_ARTIFACTS")
	if dir == "" {
		return
	}
	dir = filepath.Join(dir, "captures")
	// #nosec G703 -- The maintainer selects the directory for E2E evidence.
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 G703 -- The evidence file is named after the test inside that directory.
	f, err := os.Create(filepath.Join(dir, strings.ReplaceAll(t.Name(), "/", "_")+"-"+name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, frame); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestWindowsCapturePixels checks that a capture holds the client's pixels
// one for one: channel order, row order and the client area's origin.
func TestWindowsCapturePixels(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session := windowsSession(t, ctx, map[string]string{"KAGO_GRID": "1"})
	frame, err := session.Capture(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if frame.Rect.Dx() != 320 || frame.Rect.Dy() != 240 {
		t.Fatalf("capture is %v, want 320x240", frame.Rect)
	}
	if mismatch := gridMismatch(frame, nil); mismatch != "" {
		t.Fatal(mismatch)
	}
}

// TestWindowsKeys checks that chords hold their modifiers as the
// application reads them with GetKeyState, that a character the layout
// types with shift gets shift, that text of any script reaches the
// application, and that every key is released afterwards. The hooks count
// the input as injected, and no human input is reported.
func TestWindowsKeys(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dir := t.TempDir()
	log, typed := filepath.Join(dir, "input"), filepath.Join(dir, "typed")
	session := windowsSession(t, ctx, map[string]string{"KAGO_INPUT_LOG": log, "KAGO_TYPED": typed, "KAGO_RECORD_ONLY": "1"})
	text := "Aé日本語😀"
	input(t, ctx, session,
		driver.Input{Kind: driver.Key, Text: "ctrl-shift-n"},
		driver.Input{Kind: driver.Key, Text: "A"},
		driver.Input{Kind: driver.Key, Text: "f5"},
		driver.Input{Kind: driver.Type, Text: text},
		driver.Input{Kind: driver.Key, Text: "minus"},
	)
	lines := awaitLog(t, ctx, log, func(line string) bool { return strings.HasPrefix(line, "key 0xbd released") })
	for _, want := range []string{"key 0x11 pressed mods=ctrl", "key 0x4e pressed mods=shift+ctrl", "key 0x41 pressed mods=shift", "key 0x74 pressed mods=none", "char U+0041 mods=shift"} {
		if !slices.Contains(lines, want) {
			t.Errorf("the client never logged %q: %q", want, lines)
		}
	}
	// The pointer can report motion in between; the last key event counts.
	keys := slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return !strings.HasPrefix(line, "key ") })
	if last := keys[len(keys)-1]; !strings.HasSuffix(last, "mods=none") {
		t.Errorf("a modifier is still held after the last key: %q", last)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		// #nosec G304 -- The receipt file is inside the test-owned directory.
		data, err := os.ReadFile(typed)
		if err == nil && strings.Contains(string(data), text) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("typed text %q, want it to hold %q: %v", data, text, err)
		}
		<-time.After(20 * time.Millisecond)
	}
	keep(t, "after-keys", ctx, session)
	inspector, ok := session.(driver.Inspector)
	if !ok {
		t.Fatal("the Windows driver has no Inspect")
	}
	state, err := inspector.Inspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := state["injected_events"].(uint64); !ok || n == 0 {
		t.Fatalf("the hooks saw no injected input: %v", state["injected_events"])
	}
	if human, ok := state["human_input"]; ok {
		t.Fatalf("injected input was taken for human input: %v", human)
	}
}

// TestWindowsChordsFromNewProcess checks chords sent by a kago process
// that has not sent input before, as every kago run is: it runs the built
// kago, since this test process has sent input in earlier tests. Its fence
// attached the input thread to the application's thread while the chord
// was still unread; AttachThreadInput resets the key state, so the
// application read ctrl-shift-n without ctrl and typed a for A.
func TestWindowsChordsFromNewProcess(t *testing.T) {
	app, binary := os.Getenv("KAGO_TESTAPP"), os.Getenv("KAGO_BIN")
	if app == "" || binary == "" {
		t.Fatal("KAGO_TESTAPP and KAGO_BIN must identify built executables")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "chords.kago.yaml")
	// The log lives in the test directory: the scenario workdir is removed
	// when the run ends.
	log := filepath.ToSlash(filepath.Join(dir, "input"))
	source := "version: '1'\napp:\n  command: " + app + "\n  size: [320, 240]\n  env: {KAGO_INPUT_LOG: '" + log + "', KAGO_RECORD_ONLY: '1'}\nscenarios:\n  - name: chords\n    steps:\n      - key: ctrl-shift-n\n      - key: A\n"
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	output := process.NewLog()
	child, err := process.Start(ctx, binary, []string{"run", "--parallel", "1", "--artifacts-dir", filepath.Join(dir, "trace"), path}, os.Environ(), "", output)
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("kago run: %v\n%s", err, output.String())
	}
	// #nosec G304 -- The log is written inside the test-owned directory.
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for _, want := range []string{"key 0x11 pressed mods=ctrl", "key 0x4e pressed mods=shift+ctrl", "key 0x41 pressed mods=shift", "char U+0041 mods=shift"} {
		if !slices.Contains(lines, want) {
			t.Errorf("the client never logged %q: %q", want, lines)
		}
	}
}

// TestWindowsPointer checks pointer input in client coordinates: every
// button, a modifier held over a click, a drag's motion, both wheel
// directions and the press times of a double-click, and that the client's
// state colours follow, in a capture kept as evidence.
func TestWindowsPointer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	log := filepath.Join(t.TempDir(), "input")
	session := windowsSession(t, ctx, map[string]string{"KAGO_INPUT_LOG": log})
	input(t, ctx, session,
		driver.Input{Kind: driver.Click, Points: []int{10, 20}, Button: driver.Left},
		driver.Input{Kind: driver.Click, Points: []int{30, 40}, Button: driver.Right},
		driver.Input{Kind: driver.Click, Points: []int{50, 60}, Button: driver.Middle},
		driver.Input{Kind: driver.Click, Points: []int{70, 80}, Modifiers: []driver.Modifier{driver.Shift}},
		driver.Input{Kind: driver.Wheel, Points: []int{90, 100, -2}, Modifiers: []driver.Modifier{driver.Ctrl}},
		driver.Input{Kind: driver.Wheel, Points: []int{90, 100, 1}},
		driver.Input{Kind: driver.Click, Points: []int{110, 120}, Count: 2},
		driver.Input{Kind: driver.Drag, Points: []int{20, 80, 200, 160}},
	)
	lines := awaitLog(t, ctx, log, func(line string) bool { return strings.HasPrefix(line, "button left release 200 160") })
	for _, want := range []string{"button left press 10 20 mods=none", "button right press 30 40 mods=none", "button middle press 50 60 mods=none", "button left press 70 80 mods=shift", "wheel -120 90 100 mods=none", "button left press 20 80 mods=none", "motion 200 160"} {
		if !slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, want) }) {
			t.Errorf("the client never logged %q: %q", want, lines)
		}
	}
	// Windows may join queued notches into one message, so the deltas add up.
	if up := wheelDelta(lines, "mods=ctrl"); up != 240 {
		t.Errorf("scrolled %d up with ctrl, want two notches of 120", up)
	}
	var times []int
	for _, line := range lines {
		if at, ok := strings.CutPrefix(line, "button left press 110 120 mods=none time="); ok {
			n, err := strconv.Atoi(at)
			if err != nil {
				t.Fatal(err)
			}
			times = append(times, n)
		}
	}
	if len(times) != 2 || times[1]-times[0] < 20 || times[1]-times[0] > 200 {
		t.Errorf("double-click press times %v, want two 20 to 200 ms apart", times)
	}
	keep(t, "after-drag", ctx, session)
	frame, err := session.Capture(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The drag paints state 6.
	if got := frame.RGBAAt(100, 100); got != (color.RGBA{R: 0x16, G: 0xa0, B: 0x85, A: 255}) {
		t.Fatalf("pixel after the drag %v, want the drag colour", got)
	}
}

// wheelDelta adds the wheel deltas of the log lines that end with suffix.
func wheelDelta(lines []string, suffix string) int {
	total := 0
	for _, line := range lines {
		var delta, x, y int
		if strings.HasSuffix(line, suffix) {
			if _, err := fmt.Sscanf(line, "wheel %d %d %d", &delta, &x, &y); err == nil {
				total += delta
			}
		}
	}
	return total
}

// TestWindowsMemory checks that Memory sums the working sets of the job's
// processes and grows by the memory the client touches.
func TestWindowsMemory(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session := windowsSession(t, ctx, nil)
	before, err := session.Memory(ctx)
	if err != nil || before == 0 {
		t.Fatalf("memory before %d: %v", before, err)
	}
	input(t, ctx, session, driver.Input{Kind: driver.Key, Text: "l"})
	deadline := time.Now().Add(10 * time.Second)
	for {
		after, err := session.Memory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if after >= before+60<<20 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("memory %d after touching 64 MiB, %d before", after, before)
		}
		<-time.After(50 * time.Millisecond)
	}
}

// TestWindowsBlockInput runs a spec with --block-input, which the elevated
// runner allows: the keyboard and mouse reach no application, yet kago's
// own input still does, and the run ends with input unblocked.
func TestWindowsBlockInput(t *testing.T) {
	if !windows.Elevated() {
		t.Skip("--block-input needs an elevated kago; the CI runner is elevated")
	}
	app := os.Getenv("KAGO_TESTAPP")
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "blocked.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], env: {KAGO_INPUT_LOG: %q}}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios: [{name: blocked, steps: [{key: x}, {shot: typed}, {click: [100, 100]}, {shot: clicked}]}]\n", app, filepath.Join(dir, "input"))
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace"), "--block-input"); code != 0 {
		t.Fatalf("blocked run exit %d", code)
	}
	// #nosec G304 -- The log is inside the test-owned directory.
	if log, err := os.ReadFile(filepath.Join(dir, "input")); err == nil {
		t.Log("the client's input log:\n" + string(log))
	}
	verifyPixel(t, filepath.Join(dir, "__screens__", screens, "blocked", "typed.png"), color.RGBA{R: 0xd3, G: 0x54, A: 255})
	verifyPixel(t, filepath.Join(dir, "__screens__", screens, "blocked", "clicked.png"), color.RGBA{R: 0x29, G: 0x80, B: 0xb9, A: 255})
}
