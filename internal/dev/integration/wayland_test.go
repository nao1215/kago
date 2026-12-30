//go:build e2e && linux

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/wayland"
	"github.com/nao1215/kago/internal/frame"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/result"
)

// waylandSession starts the Wayland driver with the test client.
func waylandSession(t *testing.T, ctx context.Context, env map[string]string) driver.Driver {
	t.Helper()
	return startSession(t, ctx, wayland.New, env)
}

// TestWaylandCapturePixels checks that a capture holds the client's pixels
// one for one: channel order, row order, the compositor's stride and the
// window's origin. After the client grows past the output, the capture is
// the part on the output, still from the window's origin.
func TestWaylandCapturePixels(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session := waylandSession(t, ctx, map[string]string{"KAGO_GRID": "1"})
	capture := func(size image.Point) {
		t.Helper()
		for {
			screen, err := session.Capture(ctx)
			if err != nil {
				t.Fatal(err)
			}
			mismatch := gridMismatch(screen, nil)
			if screen.Rect.Size() == size && mismatch == "" {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("capture %v never matched the grid of %v: %s", screen.Rect.Size(), size, mismatch)
			case <-session.Changes():
			}
		}
	}
	capture(image.Pt(320, 240))
	// F9 makes the client draw itself at 400x300 over a 320x240 output.
	input(t, ctx, session, gui.Input{Kind: gui.Key, Text: "f9"})
	capture(image.Pt(320, 240))
}

// keyLog holds the key presses of KAGO_INPUT_LOG as keysym and modifier
// mask, and whether the last modifier state had every modifier released.
func keyLog(t *testing.T, lines []string) (presses [][2]uint64, released bool) {
	t.Helper()
	for _, line := range lines {
		var sym, mods uint64
		var err error
		switch fields := strings.Fields(line); {
		case len(fields) == 4 && fields[0] == "key" && fields[2] == "pressed":
			if sym, err = strconv.ParseUint(fields[1], 0, 32); err == nil {
				mods, err = strconv.ParseUint(strings.TrimPrefix(fields[3], "mods="), 10, 32)
			}
			// Modifier keys report the mask before they changed it.
			if sym < 0xffe1 || sym > 0xffee {
				presses = append(presses, [2]uint64{sym, mods})
			}
		case len(fields) == 2 && fields[0] == "modifiers":
			released = fields[1] == "0"
		}
		if err != nil {
			t.Fatal(line, err)
		}
	}
	return presses, released
}

// TestWaylandKeys checks every character of the US layout, shifted ones
// with shift held, more characters outside it than kago has spare keys,
// the key names of shifted characters and a chord: the client sees each keysym with the right modifiers, and
// no modifier stays held.
func TestWaylandKeys(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dir := t.TempDir()
	log, typed := filepath.Join(dir, "input"), filepath.Join(dir, "typed")
	session := waylandSession(t, ctx, map[string]string{"KAGO_INPUT_LOG": log, "KAGO_TYPED": typed, "KAGO_RECORD_ONLY": "1"})
	var us strings.Builder
	for r := rune(' '); r <= '~'; r++ {
		us.WriteRune(r)
	}
	// Fifteen characters outside the layout, three more than the spare keys.
	text := us.String() + "あいうえおかきくけこさしすせそ" + "あ"
	// Key names of shifted characters, as rosier's help key question.
	named := []string{"question", "plus", "less", "greater"}
	inputs := []gui.Input{{Kind: gui.Type, Text: text}}
	for _, name := range named {
		inputs = append(inputs, gui.Input{Kind: gui.Key, Text: name})
	}
	input(t, ctx, session, append(inputs, gui.Input{Kind: gui.Key, Text: "ctrl-shift-n"})...)
	awaitLog(t, ctx, log, func(line string) bool { return line == "key 0x4e released mods=5" })
	lines := awaitLog(t, ctx, log, func(line string) bool { return line == "key 0xffe3 released mods=4" })
	// #nosec G304 -- The receipt is written inside the test-owned directory.
	if data, err := os.ReadFile(typed); err != nil || !strings.HasPrefix(string(data), text) {
		t.Fatalf("typed %q (%v), want %q", data, err, text)
	}
	presses, released := keyLog(t, lines)
	want := make([][2]uint64, 0, len(text)+1)
	for _, r := range text {
		// #nosec G115 -- A rune of a string is a code point, never negative.
		sym, mods := uint64(r), uint64(0)
		if r >= 0x100 {
			sym |= 0x01000000
		}
		if strings.ContainsRune(`~!@#$%^&*()_+{}|:"<>?ABCDEFGHIJKLMNOPQRSTUVWXYZ`, r) {
			mods = 1
		}
		want = append(want, [2]uint64{sym, mods})
	}
	want = append(want, [2]uint64{'?', 1}, [2]uint64{'+', 1}, [2]uint64{'<', 1}, [2]uint64{'>', 1}, [2]uint64{'N', 5})
	if fmt.Sprint(presses) != fmt.Sprint(want) {
		t.Fatalf("key presses\n got %v\nwant %v", presses, want)
	}
	if !released {
		t.Fatal("a modifier stayed held after the chord")
	}
}

// TestWaylandChordWithASpareKey checks that a chord whose key is outside
// the US layout replaces the keymap before it presses the chord's modifier.
// A client that rebuilds its keyboard state on a new keymap, as Qt does,
// would otherwise read the key without Control: the compositor does not
// send the modifiers again after the keymap.
func TestWaylandChordWithASpareKey(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dir := t.TempDir()
	log, events := filepath.Join(dir, "input"), filepath.Join(dir, "events")
	session := waylandSession(t, ctx, map[string]string{"KAGO_INPUT_LOG": log, "KAGO_EVENT_LOG": events, "KAGO_RECORD_ONLY": "1"})
	input(t, ctx, session, gui.Input{Kind: gui.Key, Text: "ctrl-é"})
	lines := awaitLog(t, ctx, log, func(line string) bool { return strings.HasPrefix(line, "key 0xffe3 released") })
	if !slices.Contains(lines, "key 0xe9 pressed mods=4") {
		t.Fatalf("é did not reach the client with Control held: %q", lines)
	}
	// #nosec G304 -- The receipt is written inside the test-owned directory.
	data, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	received := strings.Fields(string(data))
	first := slices.Index(received, "key")
	if first < 0 || slices.Contains(received[first:], "mapping") {
		t.Fatalf("the keymap changed after the chord's first key: %q", received)
	}
}

// TestWaylandCarriageReturn checks that a carriage return in typed text
// presses the enter key, as a line feed does and as on Windows and macOS,
// rather than a spare key bound to U+000D.
func TestWaylandCarriageReturn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	session := waylandSession(t, ctx, map[string]string{"KAGO_TRACE_INPUTS": "1", "KAGO_RECORD_ONLY": "1"})
	input(t, ctx, session, gui.Input{Kind: gui.Type, Text: "x\rz"}, gui.Input{Kind: gui.Key, Text: "enter"})
	var codes []string
	for {
		output, changed := session.Output()
		codes = codes[:0]
		for _, line := range strings.Split(output, "\n") {
			if code, ok := strings.CutPrefix(line, "keycode="); ok {
				codes = append(codes, strings.Fields(code)[0])
			}
		}
		if len(codes) >= 4 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("pressed keycodes %v, want four", codes)
		case <-changed:
		}
	}
	if codes[1] != codes[3] {
		t.Fatalf("the carriage return pressed keycode %s, the enter key %s (all %v)", codes[1], codes[3], codes)
	}
}

// pointerLog holds the button and scroll lines of KAGO_INPUT_LOG and the
// motions between them.
type pointerLog struct {
	buttons, scrolls []string
	motions          [][]string
}

func readPointerLog(lines []string) pointerLog {
	var p pointerLog
	var motion []string
	for _, line := range lines {
		switch fields := strings.Fields(line); fields[0] {
		case "button":
			p.buttons = append(p.buttons, line)
			p.motions = append(p.motions, motion)
			motion = nil
		case "motion":
			motion = append(motion, strings.Join(fields[1:], " "))
		case "axis", "discrete", "frame":
			p.scrolls = append(p.scrolls, line)
		}
	}
	return p
}

// eventTime returns the time= field of a button line.
func eventTime(t *testing.T, line string) int {
	t.Helper()
	_, value, _ := strings.Cut(line, "time=")
	n, err := strconv.Atoi(value)
	if err != nil {
		t.Fatal(line, err)
	}
	return n
}

// TestWaylandPointer checks where and how each pointer action reaches the
// client: positions in window coordinates, the left, right and middle
// buttons, the event-time gap of a double click, the motions of a drag
// and the direction and steps of the wheel.
func TestWaylandPointer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	log := filepath.Join(t.TempDir(), "input")
	session := waylandSession(t, ctx, map[string]string{"KAGO_INPUT_LOG": log})
	input(t, ctx, session,
		gui.Input{Kind: gui.Click, Points: []int{50, 60}},
		gui.Input{Kind: gui.Click, Points: []int{51, 61}, Button: gui.Right},
		gui.Input{Kind: gui.Click, Points: []int{52, 62}, Button: gui.Middle},
		gui.Input{Kind: gui.Click, Points: []int{70, 80}, Count: 2},
		gui.Input{Kind: gui.Drag, Points: []int{20, 30, 120, 130}},
		gui.Input{Kind: gui.Wheel, Points: []int{80, 80, -2}},
		gui.Input{Kind: gui.Wheel, Points: []int{80, 80, 3}},
		// The client logs this motion after every scroll before it.
		gui.Input{Kind: gui.Move, Points: []int{81, 81}},
	)
	lines := awaitLog(t, ctx, log, func(line string) bool { return line == "motion 81 81" })
	p := readPointerLog(lines)
	want := []string{"272 press 50 60", "272 release 50 60", "273 press 51 61", "273 release 51 61", "274 press 52 62", "274 release 52 62", "272 press 70 80", "272 release 70 80", "272 press 70 80", "272 release 70 80", "272 press 20 30", "272 release 120 130"}
	if len(p.buttons) != len(want) {
		t.Fatalf("button events %q, want %q", p.buttons, want)
	}
	for i, line := range p.buttons {
		if !strings.HasPrefix(line, "button "+want[i]+" mods=0 ") {
			t.Fatalf("button event %d is %q, want %q", i, line, want[i])
		}
	}
	if gap := eventTime(t, p.buttons[8]) - eventTime(t, p.buttons[6]); gap < 30 || gap > 60 {
		t.Fatalf("the presses of the double click are %d ms apart in event time, want 30 to 60", gap)
	}
	if drag := p.motions[11]; len(drag) < 5 || drag[len(drag)-1] != "120 130" {
		t.Fatalf("drag motions %q, want five or more ending at 120 130", drag)
	}
	scrolls := strings.Join(p.scrolls, ";")
	// One frame per notch, as a mouse wheel sends them: a client that
	// makes one scroll event of a frame sees every notch.
	up, down := "discrete 0 -1;axis 0 -15 mods=0;frame", "discrete 0 1;axis 0 15 mods=0;frame"
	if want := strings.Join([]string{up, up, down, down, down}, ";"); scrolls != want {
		t.Fatalf("scroll events %q, want up two notches then down three, a frame each", p.scrolls)
	}
}

// TestWaylandModifiedPointerToAnUnfocusedWindow checks that a scroll and a
// click with a modifier reach a window without the keyboard focus with the
// modifier held, as they do under X11: the helper's dialog of another
// process holds the focus when kago presses ctrl over the subject beside it.
func TestWaylandModifiedPointerToAnUnfocusedWindow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	log := filepath.Join(t.TempDir(), "input")
	session := waylandSession(t, ctx, map[string]string{"KAGO_INPUT_LOG": log})
	input(t, ctx, session, gui.Input{Kind: gui.Key, Text: "f11"})
	if err := session.SelectWindow(ctx, gui.Active); err != nil {
		t.Fatal(err)
	}
	if err := session.SelectWindow(ctx, gui.Subject); err != nil {
		t.Fatal(err)
	}
	input(t, ctx, session, gui.Input{Kind: gui.Wheel, Points: []int{300, 220, 1}, Modifiers: []gui.Modifier{"ctrl"}})
	input(t, ctx, session, gui.Input{Kind: gui.Click, Points: []int{300, 220}, Modifiers: []gui.Modifier{"ctrl"}})
	lines := awaitLog(t, ctx, log, func(line string) bool { return strings.HasPrefix(line, "button 272 release") })
	p := readPointerLog(lines)
	if len(p.scrolls) != 3 || p.scrolls[1] != "axis 0 15 mods=4" {
		t.Fatalf("scroll events %q, want a notch down with ctrl (mask 4)", p.scrolls)
	}
	if len(p.buttons) != 2 || !strings.HasPrefix(p.buttons[0], "button 272 press 300 220 mods=4 ") {
		t.Fatalf("button events %q, want a press at 300 220 with ctrl (mask 4)", p.buttons)
	}
}

// TestWaylandPointerEntersWithMotion checks that a click on a window the
// pointer was not over reaches it with a motion to the clicked point, as a
// mouse moved there does: a toolkit such as gpui shows hover feedback on
// motion only, not on wl_pointer.enter. The pointer moves from the main
// window to the second one and back.
func TestWaylandPointerEntersWithMotion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	log := filepath.Join(t.TempDir(), "input")
	session := waylandSession(t, ctx, map[string]string{"KAGO_INPUT_LOG": log})
	input(t, ctx, session, gui.Input{Kind: gui.Click, Points: []int{10, 10}}, gui.Input{Kind: gui.Key, Text: "f7"})
	if err := session.SelectWindow(ctx, gui.Active); err != nil {
		t.Fatal(err)
	}
	input(t, ctx, session, gui.Input{Kind: gui.Click, Points: []int{40, 30}})
	if err := session.SelectWindow(ctx, gui.Subject); err != nil {
		t.Fatal(err)
	}
	input(t, ctx, session, gui.Input{Kind: gui.Click, Points: []int{300, 220}})
	lines := awaitLog(t, ctx, log, func(line string) bool { return strings.HasPrefix(line, "button 272 press 300 220 ") })
	// A press on an unfocused window moves the keyboard focus first, so
	// keyboard lines can come between the motion and the press.
	var presses int
	last := ""
	for _, line := range lines {
		var x, y int
		if strings.HasPrefix(line, "motion ") {
			last = line
		}
		if _, err := fmt.Sscanf(line, "button 272 press %d %d", &x, &y); err != nil {
			continue
		}
		presses++
		if want := fmt.Sprintf("motion %d %d", x, y); last != want {
			t.Errorf("%q follows %q, want %q", line, last, want)
		}
		last = ""
	}
	if presses != 3 {
		t.Fatalf("%d presses in %q, want 3", presses, lines)
	}
}

// TestWaylandDragReachesBatchingClients checks that a drag presses where it
// starts and releases where it ends for clients that handle input in
// batches. A "read" client handles the events of one socket read at the
// pointer position after it, as iced does: a drag sent in one burst reached
// iced as a click at its end point. A "frame" client handles the events of
// one frame together and ignores the moves of the frame that releases, as
// egui does: egui ended the selection where an earlier move left it.
func TestWaylandDragReachesBatchingClients(t *testing.T) {
	for _, batch := range []string{"read", "frame"} {
		t.Run(batch, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			log := filepath.Join(t.TempDir(), "input")
			session := waylandSession(t, ctx, map[string]string{"KAGO_INPUT_LOG": log, "KAGO_BATCHED_POINTER": batch})
			input(t, ctx, session, gui.Input{Kind: gui.Drag, Points: []int{20, 30, 120, 130}})
			lines := awaitLog(t, ctx, log, func(line string) bool { return strings.HasPrefix(line, "button 272 release") })
			p := readPointerLog(lines)
			if len(p.buttons) != 2 || !strings.HasPrefix(p.buttons[0], "button 272 press 20 30 ") || !strings.HasPrefix(p.buttons[1], "button 272 release 120 130 ") {
				t.Fatalf("button events %q, want a press at 20 30 and a release at 120 130", p.buttons)
			}
		})
	}
}

// TestWaylandMemory checks that Memory follows the client's resident
// memory: the l key allocates and touches 64 MiB.
func TestWaylandMemory(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	checkMemoryGrowth(t, ctx, waylandSession(t, ctx, nil))
}

// TestWaylandStopReportsTheCloseStatus checks that Stop sends
// xdg_toplevel.close and reports the status the client exits with.
func TestWaylandStopReportsTheCloseStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session := waylandSession(t, ctx, map[string]string{"KAGO_CLOSE_STATUS": "3"})
	exit, err := session.Stop(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if exit.Request != "xdg_toplevel.close" || exit.Code != 3 || exit.Signal != "" || exit.Unrequested {
		t.Fatalf("exit %+v, want status 3 after xdg_toplevel.close", exit)
	}
}

// waylandReport runs source with kago snapshot update under the Wayland
// driver and returns the steps of its only scenario.
func waylandReport(t *testing.T, name, source string) (string, []result.Trace) {
	t.Helper()
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, name+".kago.yaml")
	// #nosec G703 -- The spec is written inside the test-owned temporary directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace"), "--display", "wayland", "--parallel", "1"); code != 0 {
		t.Fatalf("%s exit %d", name, code)
	}
	// #nosec G304 -- The report is generated inside this test's directory.
	data, err := os.ReadFile(filepath.Join(dir, "trace", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var results []result.Result
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "__screens__", "linux-wayland-320x240", name), results[0].Steps
}

// TestWaylandSubjectRules fixes which window each step addresses. A second
// window, focused or not, never replaces the subject, and window: active
// addresses it for one step. sway destroys a hidden window's container and
// gives the window a new container id when it shows again: the subject
// follows it there. A subject retitled away from window_title stays the
// subject.
func TestWaylandSubjectRules(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	source := fmt.Sprintf(`version: '1'
app: {command: %q, size: [320, 240], window_title: '^kago main$'}
settling: {stable_for: 300ms, timeout: 15s}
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
      - key: t
      - shot: retitled
`, app)
	base, steps := waylandReport(t, "subject", source)
	main, second, typed := [3]byte{0x18, 0x30, 0x46}, [3]byte{0x27, 0xae, 0x60}, [3]byte{0xd3, 0x54, 0x00}
	for name, want := range map[string]struct {
		size  image.Point
		pixel [3]byte
	}{
		"main-with-second": {image.Pt(320, 240), main},
		"secondary":        {image.Pt(160, 120), second},
		"secondary-input":  {image.Pt(160, 120), [3]byte{0x29, 0x80, 0xb9}},
		"returned":         {image.Pt(320, 240), main},
		"main-input":       {image.Pt(320, 240), typed},
		"retitled":         {image.Pt(320, 240), typed},
		"remapped":         {image.Pt(320, 240), typed},
	} {
		// #nosec G304 -- The image was approved inside the test's directory.
		f, err := os.Open(filepath.Join(base, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		screen, err := frame.DecodePNG(f)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			t.Fatal(err)
		}
		// The bottom-right pixel lies outside the second window, which sway
		// centres, so a subject shot that captured it fails here.
		got := screen.RGBAAt(want.size.X-1, want.size.Y-1)
		if screen.Rect.Size() != want.size || [3]byte{got.R, got.G, got.B} != want.pixel {
			t.Fatalf("%s is %v with corner %v, want %v with %v", name, screen.Rect.Size(), got, want.size, want.pixel)
		}
	}
	subject := steps[0].AfterState["subject_window"]
	for i, step := range steps {
		state := step.AfterState
		remapped := i >= 9 // from the f8 step on
		if (state["subject_window"] != subject) != remapped {
			t.Fatalf("step %d (%+v) has subject %v, first %v", i+1, step.Step, state["subject_window"], subject)
		}
		if (state["window"] != state["subject_window"]) != (step.Step.Window == "active") {
			t.Fatalf("step %d (%+v) addresses %v with subject %v", i+1, step.Step, state["window"], state["subject_window"])
		}
	}
	t.Logf("sway gave the shown subject container %v after %v", steps[len(steps)-1].AfterState["subject_window"], subject)
}

// TestWaylandAwaitInputReadIgnoresAnIdleConnection checks that a second
// connection of the client that never reads, like a helper thread's, does
// not hold AwaitInputRead: the key goes to the window's connection, which
// reads it.
func TestWaylandAwaitInputReadIgnoresAnIdleConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session := waylandSession(t, ctx, map[string]string{"KAGO_IDLE_CONNECTION": "1"})
	if err := session.Input(ctx, gui.Input{Kind: gui.Key, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	read, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if err := session.AwaitInputRead(read); err != nil {
		t.Fatalf("AwaitInputRead with an idle connection: %v", err)
	}
}

// TestWaylandSettlesAfterBusyHandling checks that settling after a key
// waits for a client that read the key and then works on the CPU before it
// paints, longer than the quiet interval: GTK 4 rendering with software GL
// read typed text and drew it more than 400 ms later, and the approval
// took the frame from before the typing.
func TestWaylandSettlesAfterBusyHandling(t *testing.T) {
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	dir := t.TempDir()
	retainFailure(t, dir)
	path := filepath.Join(dir, "busy.kago.yaml")
	source := fmt.Sprintf("version: '1'\napp: {command: %q, size: [320, 240], env: {KAGO_BUSY_DRAW: 800ms}}\nsettling: {stable_for: 300ms, timeout: 5s}\nscenarios: [{name: busy, steps: [{key: x}, {shot: typed}]}]\n", app)
	// #nosec G703 -- The fixture is written inside the test-owned directory.
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if code := approve(t, path, filepath.Join(dir, "trace")); code != 0 {
		t.Fatalf("busy client exit %d", code)
	}
	verifyPixel(t, filepath.Join(dir, "__screens__", screens, "busy", "typed.png"), color.RGBA{R: 0xd3, G: 0x54, A: 255})
}

// TestWaylandDamageAnywhereIsAChange checks that a repaint far from the
// output pixel the damage watcher copies still counts as a change: the m
// key toggles a marker in the window's bottom-right corner.
func TestWaylandDamageAnywhereIsAChange(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session := waylandSession(t, ctx, nil)
	inspector, ok := session.(driver.Inspector)
	if !ok {
		t.Fatal("the Wayland driver reports no state")
	}
	count := func() uint64 {
		t.Helper()
		state, err := inspector.Inspect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		n, ok := state["damage_events"].(uint64)
		if !ok {
			t.Fatalf("damage_events is %#v", state["damage_events"])
		}
		return n
	}
	before := count()
	input(t, ctx, session, gui.Input{Kind: gui.Key, Text: "m"})
	for count() == before {
		select {
		case <-ctx.Done():
			t.Fatal("the marker's repaint was not counted as damage")
		case <-time.After(20 * time.Millisecond):
		}
	}
}
