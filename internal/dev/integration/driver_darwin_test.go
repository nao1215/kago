//go:build e2e && darwin

package integration

import (
	"context"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/macos"
)

// macosSession starts the macOS driver with the test client.
func macosSession(t *testing.T, ctx context.Context, env map[string]string) driver.Driver {
	t.Helper()
	return startSession(t, ctx, macos.New, env)
}

// cornerRadius bounds the rounded corners of a macOS window, which its
// capture leaves transparent and the driver makes opaque black. macOS 26
// rounds them more than macOS 15: pixel (0, 216) of a 320x240 window, 24
// pixels from the bottom, already lay in the curve.
const cornerRadius = 32

// inCorner reports whether (x, y) of a width by height frame lies in a
// corner square that a window's rounded corner can cut.
func inCorner(x, y, width, height int) bool {
	return (x < cornerRadius || x >= width-cornerRadius) && (y < cornerRadius || y >= height-cornerRadius)
}

// TestMacOSCapturePixels checks that a capture holds the client's pixels
// one for one, the title bar left out: channel order, row order and the
// client area's origin, apart from the rounded corners and the top row,
// where the system draws the title bar's separator over the content.
func TestMacOSCapturePixels(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session := macosSession(t, ctx, map[string]string{"KAGO_GRID": "1"})
	frame := keepFrame(t, "grid", ctx, session)
	if frame.Rect.Dx() != 320 || frame.Rect.Dy() != 240 {
		t.Fatalf("capture is %v, want 320x240", frame.Rect)
	}
	if mismatch := gridMismatch(frame, func(x, y int) bool { return y == 0 || inCorner(x, y, 320, 240) }); mismatch != "" {
		t.Fatal(mismatch)
	}
}

// TestMacOSKeys checks that chords hold their modifiers as the client reads
// them from the events, that a character the US layout types with shift
// gets shift, that text of any script reaches the client, and that every
// modifier is released afterwards.
func TestMacOSKeys(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dir := t.TempDir()
	log, typed := filepath.Join(dir, "input"), filepath.Join(dir, "typed")
	session := macosSession(t, ctx, map[string]string{"KAGO_INPUT_LOG": log, "KAGO_TYPED": typed, "KAGO_RECORD_ONLY": "1"})
	text := "Aé日本語😀"
	input(t, ctx, session,
		driver.Input{Kind: driver.Key, Text: "ctrl-shift-n"},
		driver.Input{Kind: driver.Key, Text: "A"},
		driver.Input{Kind: driver.Key, Text: "f5"},
		driver.Input{Kind: driver.Type, Text: text},
		driver.Input{Kind: driver.Key, Text: "minus"},
	)
	lines := awaitLog(t, ctx, log, func(line string) bool { return strings.HasPrefix(line, "key 0x1b released") })
	for _, want := range []string{"key 0x3b pressed mods=ctrl", "key 0x2d pressed mods=shift+ctrl", "key 0x00 pressed mods=shift", "key 0x60 pressed mods=none", "char U+0041 mods=shift"} {
		if !slices.Contains(lines, want) {
			t.Errorf("the client never logged %q: %q", want, lines)
		}
	}
	if last := lines[len(lines)-1]; !strings.HasSuffix(last, "mods=none") {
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
			// #nosec G304 -- The log is inside the test-owned directory.
			got, logErr := os.ReadFile(log)
			t.Fatalf("typed text %q, want it to hold %q: %v; the client's input log (%v):\n%s", data, text, err, logErr, got)
		}
		<-time.After(20 * time.Millisecond)
	}
	keepFrame(t, "after-keys", ctx, session)
}

// TestMacOSPointer checks pointer input in client coordinates: every
// button, a modifier held over a click, a drag's motion, both wheel
// directions and the click count of a double-click, and that the client's
// state colours follow.
func TestMacOSPointer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	log := filepath.Join(t.TempDir(), "input")
	session := macosSession(t, ctx, map[string]string{"KAGO_INPUT_LOG": log})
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
	for _, want := range []string{"button left press 10 20 mods=none", "button right press 30 40 mods=none", "button middle press 50 60 mods=none", "button left press 70 80 mods=shift", "button left press 20 80 mods=none", "motion 200 160"} {
		if !slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, want) }) {
			t.Errorf("the client never logged %q: %q", want, lines)
		}
	}
	if up, down := wheelLines(lines, "mods=ctrl"), wheelLines(lines, "mods=none"); up <= 0 || down >= 0 {
		t.Errorf("scrolled %g with ctrl and %g without, want up then down", up, down)
	}
	// macOS joins scroll events the client has not read; each notch must
	// still arrive as its own event.
	if n := wheelEventCount(lines, "mods=ctrl"); n != 2 {
		t.Errorf("the client read %d wheel events with ctrl, want one per notch, 2: %q", n, lines)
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
	if len(times) != 2 || times[1]-times[0] > 200 {
		t.Errorf("double-click press times %v, want two within 200 ms", times)
	}
	frame := keepFrame(t, "after-drag", ctx, session)
	// The drag paints state 6.
	if got := frame.RGBAAt(100, 100); got != (color.RGBA{R: 0x16, G: 0xa0, B: 0x85, A: 255}) {
		t.Fatalf("pixel after the drag %v, want the drag colour", got)
	}
}

// wheelEventCount counts the wheel events of the log lines that end with suffix.
func wheelEventCount(lines []string, suffix string) int {
	n := 0
	for _, line := range lines {
		if strings.HasPrefix(line, "wheel ") && strings.HasSuffix(line, suffix) {
			n++
		}
	}
	return n
}

// wheelLines adds the wheel deltas of the log lines that end with suffix.
func wheelLines(lines []string, suffix string) float64 {
	total := 0.0
	for _, line := range lines {
		var delta float64
		var x, y int
		if strings.HasSuffix(line, suffix) {
			if _, err := fmt.Sscanf(line, "wheel %g %d %d", &delta, &x, &y); err == nil {
				total += delta
			}
		}
	}
	return total
}

// TestMacOSMemory checks that Memory sums the resident sizes of the
// group's processes and grows by the memory the client touches.
func TestMacOSMemory(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	checkMemoryGrowth(t, ctx, macosSession(t, ctx, nil))
}

// TestMacOSStop checks that Stop presses the close button, which the
// client answers by exiting cleanly, and that a client that ignores it is
// terminated after the grace.
func TestMacOSStop(t *testing.T) {
	for _, test := range []struct {
		name   string
		env    map[string]string
		signal string
	}{
		{"closes", nil, ""},
		{"ignores", map[string]string{"KAGO_DELETE": "ignore"}, "SIGTERM"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			session := macosSession(t, ctx, test.env)
			exit, err := session.Stop(ctx, 0)
			if err != nil {
				t.Fatal(err)
			}
			if exit.Unrequested || exit.Signal != test.signal || exit.Code != 0 || exit.Crash != "" {
				t.Fatalf("exit %+v, want the close request answered with signal %q", exit, test.signal)
			}
		})
	}
}

// TestMacOSHumanInputStops posts a pointer move through the HID system, as
// a mouse would, and checks that the next operation fails with KGO4006 and
// that Stop still ends the application.
func TestMacOSHumanInputStops(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session := macosSession(t, ctx, nil)
	input(t, ctx, session, driver.Input{Kind: driver.Key, Text: "x"})
	postHIDMove(t, 600, 500)
	err := session.Input(ctx, driver.Input{Kind: driver.Key, Text: "r"})
	if err == nil || !strings.HasPrefix(err.Error(), diag.HumanInput.String()) {
		t.Fatalf("input after a human move: %v, want %s", err, diag.HumanInput)
	}
	if _, err := session.Stop(ctx, 0); err != nil {
		t.Fatalf("stop after human input: %v", err)
	}
}

// postHIDMove posts a pointer move at the HID event tap, where a mouse's
// events enter, and waits until the HID system counted it as a device's:
// the counter follows the post a moment later.
func postHIDMove(t *testing.T, x, y float64) {
	t.Helper()
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW)
	if err != nil {
		t.Fatal(err)
	}
	type cgPoint struct{ X, Y float64 }
	var create func(source uintptr, kind uint32, at cgPoint, button uint32) uintptr
	var post func(tap uint32, event uintptr)
	var counter func(state, kind uint32) uint32
	purego.RegisterLibFunc(&create, cg, "CGEventCreateMouseEvent")
	purego.RegisterLibFunc(&post, cg, "CGEventPost")
	purego.RegisterLibFunc(&counter, cg, "CGEventSourceCounterForEventType")
	const hidEventTap, hidState, mouseMoved = 0, 1, 5
	before := counter(hidState, mouseMoved)
	post(hidEventTap, create(0, mouseMoved, cgPoint{X: x, Y: y}, 0))
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(2 * time.Second)
	for counter(hidState, mouseMoved) == before {
		select {
		case <-deadline:
			t.Fatal("the HID system did not count the posted move")
		case <-tick.C:
		}
	}
}

// TestMacOSDragAfterABusyPress checks that every move of a drag reaches an
// application still busy with the press as an event of its own. macOS joins
// moves the application has not read into one at the last point: rosier,
// busy with the press, read one move at the end of the drag, over its
// filmstrip, and never panned.
func TestMacOSDragAfterABusyPress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	log := filepath.Join(t.TempDir(), "input")
	session := macosSession(t, ctx, map[string]string{"KAGO_INPUT_LOG": log, "KAGO_SLOW_PRESS": "300ms"})
	input(t, ctx, session, driver.Input{Kind: driver.Drag, Points: []int{20, 80, 200, 160}})
	lines := awaitLog(t, ctx, log, func(line string) bool { return strings.HasPrefix(line, "button left release") })
	for _, want := range []string{"motion 56 96", "motion 92 112", "motion 128 128", "motion 164 144", "motion 200 160"} {
		if !slices.Contains(lines, want) {
			t.Errorf("the client never read %q, one of the drag's five moves: %q", want, lines)
		}
	}
	if !slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "button left release 200 160") }) {
		t.Errorf("the client read the release elsewhere than (200, 160): %q", lines)
	}
}

// TestMacOSFitWaitsForABusyApplication checks that sizing the window of an
// application that turns busy on its main thread once its window is placed
// waits for it: the test client, moved by the fit, answers no accessibility
// request for 8s, longer than kago's request timeout, so setting its frame
// fails with kAXErrorCannotComplete until it is free again. rosier, which
// starts loading its library once its window is up, failed launch with
// KGO4005 there.
func TestMacOSFitWaitsForABusyApplication(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	session := macosSession(t, ctx, map[string]string{"KAGO_SLOW_MOVE": "8s"})
	frame := keepFrame(t, "busy-move", ctx, session)
	if frame.Rect.Dx() != 320 || frame.Rect.Dy() != 240 {
		t.Fatalf("capture is %v, want 320x240", frame.Rect)
	}
}
