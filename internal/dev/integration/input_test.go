//go:build e2e && (linux || windows || darwin)

package integration

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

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

// TestHeadlessLateReactionToInput checks that a shot after an input matches
// once an application shows its reaction after the settling quiet interval:
// the test application's d key changes the window 250 ms after it read the
// key, past a 100 ms quiet interval, to the state x shows at once. On CI,
// Swing and Qt applications reacted to ctrl-a that late. The drivers' fences
// already cover this delay locally; the engine's unit test reproduces the
// late reaction the fences missed on CI.
func TestHeadlessLateReactionToInput(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "late.kago.yaml")
	write := func(key string) {
		t.Helper()
		source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240]}\nsettling: {stable_for: 100ms, timeout: 10s}\nscenarios:\n  - name: late\n    steps:\n      - key: %s\n      - shot: changed\n", app, key)
		// #nosec G703 -- The YAML path is inside the test-owned temporary directory.
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("x")
	if code := approve(t, path, filepath.Join(dir, "approve")); code != 0 {
		t.Fatalf("approval exit %d", code)
	}
	approved, err := filepath.Glob(filepath.Join(dir, "__screens__", "*", "late", "changed.png"))
	if err != nil || len(approved) != 1 {
		t.Fatalf("approved images %v: %v", approved, err)
	}
	// The approved image shows the state after the key, which d reaches late.
	verifyPixel(t, approved[0], color.RGBA{R: 0xd3, G: 0x54, A: 255})
	write("d")
	if code := kago(t, []string{"run"}, path, filepath.Join(dir, "check")); code != 0 {
		t.Fatalf("the shot compared the frame from before the late reaction: exit %d", code)
	}
}

// TestHeadlessBurstWhileBusy checks that a burst's inputs reach an
// application that is not reading events, in order and none lost: the test
// application's b key keeps it from reading events for 1.2s, and the burst
// sends its other inputs during that time instead of settling after b.
func TestHeadlessBurstWhileBusy(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "burst.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], env: {KAGO_TYPED: '${workdir}/typed'}}\nsettling: {stable_for: 300ms, timeout: 15s}\nscenarios: [{name: burst, steps: [{burst: [{key: b}, {type: xyz}, {key: r}]}, {wait: {file: typed, equals: bxyzr, timeout: 5s}}]}]\n", app)
	// #nosec G703 -- The YAML path is inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := invoke(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("burst exit %d", code)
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
			if test.key == "y" {
				// The Wayland driver tells a key handled by the client's CPU
				// use, and y sleeps.
				skipOn(t, "wayland", "the Wayland driver cannot tell a key read from a key handled by a sleeping client")
			}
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
			verifyPixel(t, filepath.Join(dir, "__screens__", screens, "busy", "typed.png"), color.RGBA{R: 0xd3, G: 0x54, A: 255})
		})
	}
}
