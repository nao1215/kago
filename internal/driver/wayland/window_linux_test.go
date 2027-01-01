//go:build linux

package wayland

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/process"
)

// swayState plays sway's layout tree and command handling for a session:
// GET_TREE answers with the windows the test set, RUN_COMMAND records the
// command and fails the ones fail names.
type swayState struct {
	mu       sync.Mutex
	windows  []node
	commands []string
	fail     func(command string) string
}

func (f *swayState) set(windows ...node) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.windows = windows
}

func (f *swayState) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.commands)
}

func (f *swayState) reply(kind uint32, payload string) (uint32, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch kind {
	case ipcGetTree:
		workspace := node{ID: 3, Type: "workspace", Floating: f.windows}
		root := node{ID: 1, Type: "root", Nodes: []node{{ID: 2, Type: "output", Name: output, Nodes: []node{workspace}}}}
		body, err := json.Marshal(root)
		if err != nil {
			panic(err)
		}
		return kind, string(body)
	case ipcRunCommand:
		f.commands = append(f.commands, payload)
		var id int64
		var width, height int
		if _, err := fmt.Sscanf(payload, "[con_id=%d] floating enable, border none, resize set width %d px height %d px", &id, &width, &height); err == nil {
			for i, w := range f.windows {
				if w.ID == id {
					f.windows[i].Rect, f.windows[i].WindowRect = rect{Width: width, Height: height}, rect{Width: width, Height: height}
				}
			}
		}
		if f.fail != nil {
			if reason := f.fail(payload); reason != "" {
				return kind, fmt.Sprintf(`[{"success":false,"error":%q}]`, reason)
			}
		}
		return kind, `[{"success":true}]`
	}
	return kind, `{}`
}

// window is an application window of pid whose client area is width x
// height at (x, y).
func window(id int64, pid int, title string, focused bool, x, y, width, height int) node {
	return node{ID: id, Type: "floating_con", PID: pid, Name: title, Focused: focused,
		Rect: rect{X: x, Y: y, Width: width, Height: height}, WindowRect: rect{Width: width, Height: height}}
}

// startProcess runs name in a process group of its own, as Launch runs the
// application, and stops it when the test ends.
func startProcess(t *testing.T, name string, args ...string) *process.Child {
	t.Helper()
	child, err := process.Start(context.Background(), name, args, os.Environ(), "", process.NewLog(), linuxhost.OwnedProcess())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, _, err := child.Stop(); err != nil {
			t.Error(err)
		}
	})
	return child
}

// exited returns a launched application that already exited.
func exited(t *testing.T) *process.Child {
	t.Helper()
	app := startProcess(t, "true")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !app.AwaitExit(ctx) {
		t.Fatal("true did not exit")
	}
	return app
}

// fakeSession is a session on a fake sway whose application is app,
// launched and with its subject discovered when the tree has a window.
func fakeSession(t *testing.T, sway *swayState, app *process.Child, timeout time.Duration) *session {
	t.Helper()
	c, err := dialIPC(fakeSway(t, sway.reply))
	if err != nil {
		t.Fatal(err)
	}
	closing(t, c.close)
	s := &session{Host: linuxhost.Host{Width: 640, Height: 400, Timeout: timeout, Log: process.NewLog(), AppLog: process.NewLog(), App: app}, ipc: c, loops: watchLoops{changes: make(chan struct{}, 1)}, windows: windows{size: [2]int{640, 400}, sized: map[int64]bool{}}}
	if _, err := s.target(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func clientOf(n node) rect { return n.client() }

// A trace frame must not wait for a subject a step hid: Capture under
// WithoutWindowWait reports ErrWindowUnavailable at once.
func TestCaptureWithoutWindowWaitDoesNotWaitForTheSubject(t *testing.T) {
	app := startProcess(t, "sleep", "60")
	sway := &swayState{}
	sway.set(window(10, app.PID(), "main", true, 0, 0, 640, 400))
	s := fakeSession(t, sway, app, 3*time.Second)
	sway.set()
	start := time.Now()
	_, err := s.Capture(driver.WithoutWindowWait(context.Background()))
	if !errors.Is(err, driver.ErrWindowUnavailable) {
		t.Fatalf("Capture returned %v, want ErrWindowUnavailable", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Capture waited %v for a hidden subject", elapsed)
	}
}

// A subject that left the tree is hidden, not replaced by the dialog that
// stayed: window: active selects the dialog, the subject stays unavailable
// and kago never moves the focus.
func TestHiddenSubjectIsNotReplacedByTheDialogOverIt(t *testing.T) {
	app := startProcess(t, "sleep", "60")
	sway := &swayState{}
	main := window(10, app.PID(), "main", false, 0, 0, 640, 400)
	dialog := window(11, app.PID(), "dialog", true, 100, 100, 200, 100)
	sway.set(main, dialog)
	s := fakeSession(t, sway, app, 2*time.Second)
	sway.set(dialog)
	ctx := context.Background()
	if err := s.SelectWindow(ctx, gui.Active); err != nil {
		t.Fatal(err)
	}
	got, err := s.target(ctx)
	if err != nil || got != clientOf(dialog) {
		t.Fatalf("window: active addressed %+v, %v; want the dialog %+v", got, err, clientOf(dialog))
	}
	if err := s.SelectWindow(ctx, gui.Subject); err != nil {
		t.Fatal(err)
	}
	if _, err := s.target(driver.WithoutWindowWait(ctx)); !errors.Is(err, driver.ErrWindowUnavailable) {
		t.Fatalf("the hidden subject resolved to %v, want ErrWindowUnavailable", err)
	}
	for _, command := range sway.sent() {
		if strings.Contains(command, "focus") {
			t.Fatalf("kago moved the focus: %q", command)
		}
	}
	// sway gives a window that maps again a new container: it is the
	// subject shown again, and kago sizes it without taking the focus.
	shown := window(12, app.PID(), "main", false, 30, 40, 640, 400)
	sway.set(dialog, shown)
	if _, err := s.target(ctx); err != nil {
		t.Fatal(err)
	}
	commands := sway.sent()
	last := commands[len(commands)-1]
	if !strings.HasPrefix(last, "[con_id=12]") || strings.Contains(last, "focus") {
		t.Fatalf("the shown subject got %q, want a resize of container 12 without focus", last)
	}
}

// The first subject is the oldest matching window, the smallest container
// id, whatever order sway lists the floating windows in.
func TestSubjectIsTheOldestWindow(t *testing.T) {
	app := startProcess(t, "sleep", "60")
	sway := &swayState{}
	sway.set(window(21, app.PID(), "newer", true, 0, 0, 640, 400), window(20, app.PID(), "older", false, 0, 0, 640, 400))
	fakeSession(t, sway, app, 2*time.Second)
	if commands := sway.sent(); len(commands) == 0 || !strings.HasPrefix(commands[0], "[con_id=20]") {
		t.Fatalf("kago sized %q first, want container 20", commands)
	}
}

// A window a step selected that leaves the tree addresses the subject
// again, as in the X11 driver.
func TestSelectedWindowThatLeftFallsBackToTheSubject(t *testing.T) {
	app := startProcess(t, "sleep", "60")
	sway := &swayState{}
	main := window(10, app.PID(), "main", false, 0, 0, 640, 400)
	dialog := window(11, app.PID(), "dialog", true, 100, 100, 200, 100)
	sway.set(main, dialog)
	s := fakeSession(t, sway, app, 2*time.Second)
	ctx := context.Background()
	if err := s.SelectWindow(ctx, gui.Active); err != nil {
		t.Fatal(err)
	}
	sway.set(main)
	got, err := s.target(ctx)
	if err != nil || got != clientOf(main) {
		t.Fatalf("after the dialog closed the step addressed %+v, %v; want the subject %+v", got, err, clientOf(main))
	}
}

// window: active stops waiting when the application exits.
func TestSelectActiveFailsWhenTheApplicationExits(t *testing.T) {
	app := startProcess(t, "sleep", "60")
	sway := &swayState{}
	sway.set(window(10, app.PID(), "main", true, 0, 0, 640, 400))
	s := fakeSession(t, sway, app, 3*time.Second)
	if _, _, err := app.Stop(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err := s.SelectWindow(context.Background(), gui.Active)
	if err == nil || !strings.Contains(err.Error(), "exited") {
		t.Fatalf("SelectWindow returned %v, want an exit error", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("SelectWindow waited %v after the application exited", elapsed)
	}
}

// Stop goes on to signal the application when sway refuses the close
// request of one window, such as one that closed after kago read the tree.
func TestStopSignalsAfterAFailedCloseRequest(t *testing.T) {
	app := startProcess(t, "sleep", "60")
	sway := &swayState{fail: func(command string) string {
		if command == "[con_id=11] kill" {
			return "No matching node."
		}
		return ""
	}}
	sway.set(window(10, app.PID(), "main", true, 0, 0, 640, 400), window(11, app.PID(), "dialog", false, 0, 0, 640, 400))
	s := fakeSession(t, sway, app, 3*time.Second)
	exit, err := s.Stop(context.Background(), 0)
	if err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if exit.Signal != "SIGTERM" || exit.Unrequested || exit.Request != closeRequest {
		t.Fatalf("Stop reported %+v, want SIGTERM after a close request", exit)
	}
	if app.Running() {
		t.Fatal("the application still runs")
	}
}

// An application that exited without a window fails discovery every time,
// not only when a select happens to see the exit first.
func TestExitedApplicationFailsDiscovery(t *testing.T) {
	sway := &swayState{}
	c, err := dialIPC(fakeSway(t, sway.reply))
	if err != nil {
		t.Fatal(err)
	}
	closing(t, c.close)
	s := &session{Host: linuxhost.Host{Width: 640, Height: 400, Timeout: time.Second, App: exited(t)}, ipc: c, windows: windows{size: [2]int{640, 400}, sized: map[int64]bool{}}}
	for range 64 {
		_, err := s.target(driver.WithoutWindowWait(context.Background()))
		if err == nil || !strings.Contains(err.Error(), "exited without a window") {
			t.Fatalf("discovery returned %v, want the exit", err)
		}
	}
}

// The application reaches sway's Wayland socket but not its IPC socket,
// even when app.env names one, and cannot route itself to another display.
func TestApplicationEnvironmentHidesSwayIPC(t *testing.T) {
	s := &session{Host: linuxhost.Host{Runtime: "/run/kago", Display: "wayland-1", Env: []string{"SWAYSOCK=/run/kago/sway-ipc.sock", "I3SOCK=/run/kago/sway-ipc.sock", "WAYLAND_DISPLAY=wayland-1", "KEEP=1"}}}
	env := s.applicationEnvironment(map[string]string{"SWAYSOCK": "/tmp/other.sock", "WAYLAND_DISPLAY": "wayland-0", "APP": "2"})
	for _, want := range []string{"SWAYSOCK=", "I3SOCK=", "WAYLAND_DISPLAY=wayland-1", "XDG_RUNTIME_DIR=/run/kago", "DISPLAY=", "KEEP=1", "APP=2"} {
		if !slices.Contains(env, want) {
			t.Errorf("application environment lacks %s: %v", want, env)
		}
	}
	for _, entry := range env {
		if strings.Contains(entry, ".sock") || entry == "WAYLAND_DISPLAY=wayland-0" {
			t.Errorf("application environment keeps %s", entry)
		}
	}
}

// Every window on the private sway is the application's, as every client
// of the X11 driver's display is: a window of a process outside the
// application's process group, such as one a launcher started with setsid,
// becomes the subject, and window: active selects such a dialog.
func TestWindowOutsideTheProcessGroupIsTheApplication(t *testing.T) {
	app := startProcess(t, "sleep", "60")
	detached := startProcess(t, "sleep", "60")
	sway := &swayState{}
	main := window(10, detached.PID(), "main", false, 0, 0, 640, 400)
	dialog := window(11, detached.PID(), "dialog", true, 100, 100, 200, 100)
	sway.set(main, dialog)
	s := fakeSession(t, sway, app, 2*time.Second)
	if s.windows.subject != main.ID {
		t.Fatalf("subject = %d, want the detached process's window %d", s.windows.subject, main.ID)
	}
	ctx := context.Background()
	if err := s.SelectWindow(ctx, gui.Active); err != nil {
		t.Fatal(err)
	}
	if got, err := s.target(ctx); err != nil || got != clientOf(dialog) {
		t.Fatalf("window: active addressed %+v, %v; want the dialog %+v", got, err, clientOf(dialog))
	}
}

// Stop sends the close request only to the windows of the application's
// process group, the processes it then signals.
func TestStopClosesOnlyTheProcessGroupsWindows(t *testing.T) {
	app := startProcess(t, "sleep", "60")
	detached := startProcess(t, "sleep", "60")
	sway := &swayState{}
	sway.set(window(10, app.PID(), "main", true, 0, 0, 640, 400), window(11, detached.PID(), "helper", false, 0, 0, 640, 400))
	s := fakeSession(t, sway, app, 3*time.Second)
	exit, err := s.Stop(context.Background(), 0)
	if err != nil || exit.Unrequested || exit.Request != closeRequest {
		t.Fatalf("Stop returned %+v, %v; want a close request", exit, err)
	}
	var kills []string
	for _, command := range sway.sent() {
		if strings.HasSuffix(command, " kill") {
			kills = append(kills, command)
		}
	}
	if !slices.Equal(kills, []string{"[con_id=10] kill"}) {
		t.Fatalf("close requests %q, want only container 10", kills)
	}
	if !detached.Running() {
		t.Fatal("Stop signaled a process outside the application's group")
	}
}

func TestResizeAndReplacementKeepOutputSize(t *testing.T) {
	app := startProcess(t, "sleep", "60")
	sway := &swayState{}
	sway.set(window(10, app.PID(), "main", true, 0, 0, 640, 400))
	s := fakeSession(t, sway, app, 2*time.Second)
	if err := s.Resize(t.Context(), 420, 300); err != nil {
		t.Fatal(err)
	}
	sway.set(window(11, app.PID(), "replacement", true, 0, 0, 640, 400))
	got, err := s.target(t.Context())
	if err != nil || got != (rect{Width: 420, Height: 300}) || s.Width != 640 || s.Height != 400 {
		t.Fatalf("client %+v on %dx%d: %v", got, s.Width, s.Height, err)
	}
	if err := s.Resize(t.Context(), 640, 400); err != nil {
		t.Fatal(err)
	}
	sent := sway.sent()
	if len(sent) != 4 || !strings.Contains(sent[1], "[con_id=10] floating enable, border none, resize set width 420 px height 300 px") || !strings.Contains(sent[2], "[con_id=11]") || !strings.Contains(sent[3], "resize set width 640 px height 400 px") {
		t.Fatal(sent)
	}
}

func TestResizeWaitsForSwayClient(t *testing.T) {
	app := startProcess(t, "sleep", "60")
	sway := &swayState{}
	main := window(10, app.PID(), "fixed", true, 0, 0, 640, 400)
	sway.set(main)
	s := fakeSession(t, sway, app, 2*time.Second)
	sway.mu.Lock()
	sway.fail = func(string) string {
		// sway accepts the command but the client keeps its original size.
		sway.windows[0] = main
		return ""
	}
	sway.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	err := s.Resize(ctx, 420, 300)
	var size *gui.SizeError
	if !errors.As(err, &size) || size.Requested != [2]int{420, 300} || size.Observed != [2]int{640, 400} || s.windows.size != size.Observed {
		t.Fatalf("fixed client: %v, retained size %v", err, s.windows.size)
	}
}
