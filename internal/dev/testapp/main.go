// Command testapp draws deterministic X11 states for engine integration tests.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/process"
)

type application struct {
	depth                     byte
	frameTicks                int
	hidden                    bool
	popup                     xproto.Window
	secondary                 xproto.Window
	focusWidget               xproto.Window
	text                      string
	startupTicks              int
	minimumTicks              int
	wrapTicks                 int
	gdkQueue                  bool
	decoyOpened               bool
	secondaryTicks            int
	secondaryExposed          bool
	protocols, ping, delete   xproto.Atom
	quit                      string
	c                         *xgb.Conn
	window                    xproto.Window
	gc                        xproto.Gcontext
	width, height             uint16
	state                     uint32
	pressed                   bool
	ready                     string
	changes                   chan uint32
	animation                 int
	marker                    bool
	markerAnimation           bool
	buffer                    xproto.Pixmap
	bufferWidth, bufferHeight uint16
}

// errClosed ends the application cleanly after WM_DELETE_WINDOW.
var errClosed = errors.New("closed by WM_DELETE_WINDOW")

func main() {
	if err := run(); err != nil && !errors.Is(err, errClosed) {
		if _, werr := fmt.Fprintln(os.Stderr, err); werr != nil {
			os.Exit(2) // stderr cannot carry the error; the distinct exit code does.
		}
		os.Exit(1)
	}
}
func run() error {
	if os.Getenv("KAGO_LAUNCH_CHILD") == "1" {
		if err := os.Unsetenv("KAGO_LAUNCH_CHILD"); err != nil {
			return err
		}
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		_, err = process.Start(context.Background(), executable, nil, os.Environ(), "", io.Discard)
		return err
	}
	if code := os.Getenv("KAGO_EXIT"); code != "" {
		// Exit before mapping a window, like an application started with bad arguments.
		status, err := strconv.Atoi(code)
		if err != nil {
			return err
		}
		os.Exit(status)
	}
	c, err := xgb.NewConn()
	if err != nil {
		return err
	}
	defer c.Close()
	if os.Getenv("KAGO_BORDER") == "1" {
		return present(c)
	}
	a := application{markerAnimation: os.Getenv("KAGO_ANIMATE_MARKER") == "1", c: c, width: 320, height: 240, ready: os.Getenv("KAGO_READY"), quit: os.Getenv("KAGO_QUIT"), changes: make(chan uint32, 8)}
	switch os.Getenv("KAGO_MIN_SIZE") {
	case "1":
		a.width, a.height = 400, 300
	case "late":
		a.minimumTicks = 3
	}
	if value := os.Getenv("KAGO_INITIAL_STATE"); value != "" {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return err
		}
		a.state = uint32(n)
	}
	if os.Getenv("KAGO_ARGB") == "1" {
		a.frameTicks = 12
	}
	if os.Getenv("KAGO_SPLASH") == "1" {
		a.startupTicks = 15
	}
	if os.Getenv("KAGO_WRAP") == "1" {
		a.wrapTicks = 10
	}
	a.gdkQueue = os.Getenv("KAGO_GDK_QUEUE") == "1"
	if os.Getenv("KAGO_DECOY") == "1" {
		if err := a.openDecoy(); err != nil {
			return err
		}
	}
	if err := a.create(); err != nil {
		return err
	}
	events := make(chan []xgb.Event)
	dispatched := make(chan struct{})
	failures := make(chan error, 1)
	go a.read(events, dispatched, failures)
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-failures:
			return err
		case state := <-a.changes:
			if a.hidden {
				if err := xproto.MapWindowChecked(a.c, a.window).Check(); err != nil {
					return err
				}
				a.hidden = false
			}
			a.state = state
			if err := a.signal("idle"); err != nil {
				return err
			}
			if err := timeline("idle", time.Now()); err != nil {
				return err
			}
			if err := a.draw(); err != nil {
				return err
			}
			if err := timeline("drawn", time.Now()); err != nil {
				return err
			}
		case <-ticker.C:
			// KAGO_QUIT names a file whose creation asks for a clean exit, as rosier's quit file does.
			if _, err := os.Stat(a.quit); a.quit != "" && err == nil {
				return nil
			}
			if err := a.tick(); err != nil {
				return err
			}
		case batch := <-events:
			for _, event := range batch {
				if err := a.event(event); err != nil {
					return err
				}
			}
			if a.gdkQueue {
				dispatched <- struct{}{}
			}
		}
	}
}

// read forwards X events to the main loop. With KAGO_GDK_QUEUE it reads like
// GDK: only once the main loop has dispatched the previous batch, it takes
// every queued event at once and answers _NET_WM_PING while reading, before
// the events read with the ping are dispatched.
func (a *application) read(events chan<- []xgb.Event, dispatched <-chan struct{}, failures chan<- error) {
	for {
		event, err := a.c.WaitForEvent()
		if err != nil {
			failures <- err
			return
		}
		if event == nil {
			return
		}
		if !a.gdkQueue {
			events <- []xgb.Event{event}
			continue
		}
		var batch []xgb.Event
		for event != nil {
			if message, ok := event.(xproto.ClientMessageEvent); ok {
				if err := a.answerPing(message); err != nil {
					failures <- err
					return
				}
			} else {
				batch = append(batch, event)
			}
			if event, err = a.c.PollForEvent(); err != nil {
				failures <- err
				return
			}
		}
		events <- batch
		<-dispatched
	}
}
func (a *application) signal(value string) error {
	if a.ready == "" {
		return nil
	}
	return os.WriteFile(a.ready, []byte(value), 0600)
}
func (a *application) event(event xgb.Event) error {
	switch e := event.(type) {
	case xproto.ExposeEvent:
		if e.Window == a.secondary {
			if os.Getenv("KAGO_SECONDARY_LATE") == "1" {
				// The second client shows only its background colour first and
				// draws its content later, like a toolkit dialog building its widgets.
				a.secondaryTicks = 20
				return nil
			}
			if os.Getenv("KAGO_SECONDARY_UNPAINTED") == "1" && !a.secondaryExposed {
				// The second client ignores its first exposure and, without a
				// background, shows nothing until it is exposed again.
				a.secondaryExposed = true
				return nil
			}
			return a.drawSecondary()
		}
		if e.Window != a.window {
			return nil
		}
		if err := a.draw(); err != nil {
			return err
		}
		if os.Getenv("KAGO_DECOY_ABOVE") == "1" && !a.decoyOpened {
			// The decoy maps over the main client, so pointer input must raise main first.
			a.decoyOpened = true
			return a.openSecondary(false)
		}
		return nil
	case xproto.ConfigureNotifyEvent:
		if e.Window != a.window {
			return nil
		}
		a.width = e.Width
		a.height = e.Height
		return a.draw()
	case xproto.MappingNotifyEvent:
		return receipt("KAGO_EVENT_LOG", "mapping")
	case xproto.FocusOutEvent:
		if os.Getenv("KAGO_SLOW_BACKDROP") != "1" || e.Event != a.window || e.Mode != xproto.NotifyModeNormal || a.secondary == 0 {
			return nil
		}
		// Repaint the inactive state only after a busy moment, like a toolkit
		// that restyles every widget when its window loses focus.
		<-time.After(800 * time.Millisecond)
		a.state = 9
		return a.draw()
	case xproto.KeyPressEvent:
		if err := receipt("KAGO_EVENT_LOG", "key"); err != nil {
			return err
		}
		return a.key(e.Detail, e.Event)
	case xproto.ClientMessageEvent:
		return a.answerPing(e)
	case xproto.ButtonPressEvent:
		if err := receipt("KAGO_EVENT_LOG", fmt.Sprintf("press@%d", e.Time)); err != nil {
			return err
		}
		if err := receipt("KAGO_POINTER_EVENTS", fmt.Sprintf("press %d %d", e.EventX, e.EventY)); err != nil {
			return err
		}
		a.pressed = e.Detail == 1
		switch e.Detail {
		case 1:
			a.state = 2
		case 3:
			a.state = 3
		case 4:
			a.state = 4
		case 5:
			a.state = 5
		}
		return a.draw()
	case xproto.ButtonReleaseEvent:
		if err := receipt("KAGO_POINTER_EVENTS", fmt.Sprintf("release %d %d", e.EventX, e.EventY)); err != nil {
			return err
		}
		a.pressed = false
	case xproto.MotionNotifyEvent:
		if a.pressed {
			a.state = 6
			return a.draw()
		}
	}
	return nil
}

// key handles a key press and, with KAGO_TRACE_INPUTS=1, prints the state it left.
func (a *application) key(code xproto.Keycode, target xproto.Window) error {
	err := a.handleKey(code, target)
	if os.Getenv("KAGO_TRACE_INPUTS") == "1" {
		_, werr := fmt.Fprintf(os.Stdout, "keycode=%d state=%d marker=%t animation=%t\n", code, a.state, a.marker, a.markerAnimation)
		err = errors.Join(err, werr)
	}
	return err
}

func (a *application) handleKey(code xproto.Keycode, target xproto.Window) error {
	received := time.Now()
	mapping, err := xproto.GetKeyboardMapping(a.c, code, 1).Reply()
	if err != nil {
		return err
	}
	if len(mapping.Keysyms) == 0 {
		return nil
	}
	sym := mapping.Keysyms[0]
	if sym&0xff000000 == 0x01000000 {
		sym &= 0x00ffffff
	}
	if err := a.receive(rune(sym)); err != nil {
		return err
	}
	if sym == 0xffc7 && a.secondary != 0 {
		// Hide the main window until the second client closes, like a
		// wizard that replaces the main window.
		a.hidden = true
		return xproto.UnmapWindowChecked(a.c, a.window).Check()
	}
	if target == a.secondary && sym != 0xff1b {
		if err := xproto.ChangeWindowAttributesChecked(a.c, target, xproto.CwBackPixel, []uint32{0x2980b9}).Check(); err != nil {
			return err
		}
		return xproto.ClearAreaChecked(a.c, true, target, 0, 0, 0, 0).Check()
	}
	switch mapping.Keysyms[0] {
	case 'd', 'g':
		if mapping.Keysyms[0] == 'g' {
			a.markerAnimation = true
		}
		if err := timeline("input", received); err != nil {
			return err
		}
		if err := a.signal("busy"); err != nil {
			return err
		}
		time.AfterFunc(250*time.Millisecond, func() { a.changes <- 1 })
		return nil
	case 'a':
		a.animation = 12
		return a.signal("busy")
	case 0xffc5:
		if err := xproto.UnmapWindowChecked(a.c, a.window).Check(); err != nil {
			return err
		}
		a.hidden = true
		state := a.state
		time.AfterFunc(300*time.Millisecond, func() { a.changes <- state })
		return nil
	case 0xffc6:
		return xproto.ConfigureWindowChecked(a.c, a.window, xproto.ConfigWindowWidth|xproto.ConfigWindowHeight, []uint32{400, 300}).Check()
	case 0xffc4:
		return a.openSecondary(false)
	case 0xffc3:
		return a.openSecondary(true)
	case 0xff1b:
		if a.secondary != 0 {
			err := xproto.DestroyWindowChecked(a.c, a.secondary).Check()
			a.secondary = 0
			if a.hidden {
				a.hidden = false
				err = errors.Join(err, xproto.MapWindowChecked(a.c, a.window).Check())
			}
			return err
		}
		a.state = 1
	case 'b':
		// Stay busy without reading events, like a toolkit loading a document
		// or compiling shaders; input sent meanwhile is read late.
		<-time.After(1200 * time.Millisecond)
		return nil
	case 'y':
		// Handle the key slowly, like a toolkit loading a module on first use.
		<-time.After(1200 * time.Millisecond)
		a.state = 1
	case 'p':
		return a.togglePopup()
	case 'q':
		// Exit mid-scenario, like a crash; the window vanishes without a replacement.
		os.Exit(0)
	case 'm':
		a.marker = !a.marker
	case 'r':
		a.state = 0
	default:
		a.state = 1
	}
	return a.draw()
}

// receive appends r to the typed text and, with KAGO_TYPED set, writes the text to that file.
func (a *application) receive(r rune) error {
	a.text += string(r)
	path := os.Getenv("KAGO_TYPED")
	if path == "" {
		return nil
	}
	// #nosec G703 -- KAGO_TYPED explicitly selects this test process's receipt file.
	return os.WriteFile(path, []byte(a.text), 0600)
}

func (a *application) tick() error {
	if a.secondaryTicks > 0 {
		a.secondaryTicks--
		if a.secondaryTicks == 0 && a.secondary != 0 {
			if err := a.drawSecondary(); err != nil {
				return err
			}
		}
	}
	if a.frameTicks > 0 {
		a.frameTicks--
		if a.frameTicks == 0 {
			if err := a.draw(); err != nil {
				return err
			}
			return a.signal("idle")
		}
	}
	if a.focusWidget != 0 {
		focus, err := xproto.GetInputFocus(a.c).Reply()
		if err != nil {
			return err
		}
		if focus.Focus == a.window {
			if err := xproto.SetInputFocusChecked(a.c, xproto.InputFocusPointerRoot, a.focusWidget, xproto.TimeCurrentTime).Check(); err != nil {
				return err
			}
		}
	}
	if a.minimumTicks > 0 {
		a.minimumTicks--
		if a.minimumTicks == 0 {
			return a.growToMinimum()
		}
	}
	if a.startupTicks > 0 {
		a.startupTicks--
		if a.startupTicks == 0 {
			return a.replaceWindow()
		}
	}
	if a.wrapTicks > 0 {
		a.wrapTicks--
		if a.wrapTicks == 0 {
			return a.wrap()
		}
	}
	if a.markerAnimation {
		a.marker = !a.marker
		if err := a.draw(); err != nil {
			return err
		}
	}
	if a.animation <= 0 {
		return nil
	}
	a.animation--
	a.state = uint32(a.animation%2) + 8
	if a.animation == 0 {
		a.state = 7
		if err := a.signal("idle"); err != nil {
			return err
		}
	}
	return a.draw()
}

func init() { xgb.Logger.SetOutput(io.Discard) }

// receipt appends line to the file the environment variable names, if any.
// KAGO_POINTER_EVENTS receives pointer positions; KAGO_EVENT_LOG the order in
// which keymap changes, key presses and button presses (with their server
// time) reach the client; KAGO_TIMELINE when a delayed redraw key was read
// and when its idle signal and redraw happened, in Unix nanoseconds, so a
// test can compare kago's measured latency with the application's own.
func receipt(variable, line string) error {
	path := os.Getenv(variable)
	if path == "" {
		return nil
	}
	// #nosec G302 G304 G703 -- The variable explicitly selects this test process's receipt file.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, line)
	return errors.Join(err, f.Close())
}

func timeline(event string, at time.Time) error {
	return receipt("KAGO_TIMELINE", fmt.Sprintf("%s %d", event, at.UnixNano()))
}
