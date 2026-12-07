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
		_, _ = fmt.Fprintln(os.Stderr, err)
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
			process.DebugMark("app changes received state=%d", state)
			if err := a.signal("idle"); err != nil {
				return err
			}
			process.DebugMark("app idle written")
			if err := a.draw(); err != nil {
				return err
			}
			process.DebugMark("app drawn state=%d", state)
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
		return logEvent("mapping")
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
		process.DebugMark("app keypress detail=%d time=%d", e.Detail, e.Time)
		if err := logEvent("key"); err != nil {
			return err
		}
		return a.key(e.Detail, e.Event)
	case xproto.ClientMessageEvent:
		return a.answerPing(e)
	case xproto.ButtonPressEvent:
		if err := logEvent(fmt.Sprintf("press@%d", e.Time)); err != nil {
			return err
		}
		if err := a.pointerReceipt("press", e.EventX, e.EventY); err != nil {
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
		if err := a.pointerReceipt("release", e.EventX, e.EventY); err != nil {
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
func (a *application) key(code xproto.Keycode, target xproto.Window) error {
	if os.Getenv("KAGO_TRACE_INPUTS") == "1" {
		defer func() {
			_, _ = fmt.Fprintf(os.Stdout, "keycode=%d state=%d marker=%t animation=%t\n", code, a.state, a.marker, a.markerAnimation)
		}()
	}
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
	a.text += string(rune(sym))
	if path := os.Getenv("KAGO_TYPED"); path != "" {
		// #nosec G703 -- KAGO_TYPED explicitly selects this test process's receipt file.
		if err := os.WriteFile(path, []byte(a.text), 0600); err != nil {
			return err
		}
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
		if err := a.signal("busy"); err != nil {
			return err
		}
		process.DebugMark("app busy written, timer armed")
		time.AfterFunc(250*time.Millisecond, func() { process.DebugMark("app timer fired"); a.changes <- 1 })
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

func (a *application) pointerReceipt(kind string, x, y int16) error {
	path := os.Getenv("KAGO_POINTER_EVENTS")
	if path == "" {
		return nil
	}
	// #nosec G304 G703 -- This test process explicitly receives its receipt path from the caller.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(file, "%s %d %d\n", kind, x, y)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// logEvent appends kind to the KAGO_EVENT_LOG file, recording the order in
// which keymap changes, key presses and button presses (with their server
// time) reach the client.
func logEvent(kind string) error {
	path := os.Getenv("KAGO_EVENT_LOG")
	if path == "" {
		return nil
	}
	// #nosec G302 G304 G703 -- KAGO_EVENT_LOG explicitly selects this test process's log file.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, kind)
	return errors.Join(err, f.Close())
}
