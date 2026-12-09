//go:build darwin

package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/ebitengine/purego/objc"
)

// cocoaApp is the macOS test client: it keeps the state and paints it, as
// the other clients do, into Cocoa windows it drives through AppKit in
// this process. Everything runs on the main thread: input is handled
// inside the view's event methods, so the application stays busy while it
// handles input, and the window changes the handling makes reach the
// window server before the method returns.
type cocoaApp struct {
	// stderrGone is set once stderr took no more writes.
	stderrGone      bool
	state           uint32
	marker          bool
	markerAnimation bool
	animation       int
	pressed         bool
	text            string
	ballast         [][]byte
	width, height   int
	ready, quit     string
	// sized is whether the main view's size has been read once.
	sized bool
	// reply names the window changes the input in hand made.
	reply   string
	changes chan uint32
	// second is whether the 160x120 second window is open, and
	// secondColor its colour.
	second      bool
	secondColor uint32
	// hidden is whether the main window is hidden.
	hidden bool
	// splashTicks counts down the ticks until the splash window gives way
	// to the main window.
	splashTicks int
	// style is the main window's style mask.
	style uint64
	// app is NSApp and controller the delegate of the main window.
	app, controller objc.ID
	// mainWindow and view are the main window and its content view.
	mainWindow, view objc.ID
	// popup is the open popup window, 0 when closed.
	popup objc.ID
	// secondWindow and secondView are the open second window and its view.
	secondWindow, secondView objc.ID
	// held keeps the main windows the client closed: an application that
	// holds a closed window, as a window controller does, leaves it in the
	// window list, off screen like a hidden one.
	held []objc.ID
	// perform and changeSel let a timer goroutine ask the main thread to
	// apply a.changes.
	perform, changeSel objc.SEL
	// err ends the event loop.
	err error
}

// errQuit ends the event loop when the quit file appears.
var errQuit = errors.New("quit file found")

const (
	// tickInterval paces the quit check, the animations and the splash.
	tickInterval = 30 * time.Millisecond
	// lateTick is how late a tick is reported on stderr: 50 ms after the
	// last, against tickInterval.
	lateTick = 20 * time.Millisecond
	// sizeInterval is the longest the main view's size goes unread.
	sizeInterval = 20 * time.Millisecond
)

func runCocoa() error {
	// A write to a closed stderr, such as a launcher's that exited, then
	// fails instead of ending the process.
	signal.Ignore(syscall.SIGPIPE)
	if err := loadFrameworks(); err != nil {
		return err
	}
	a, err := newCocoaApp()
	if err != nil {
		return err
	}
	pool := class("NSAutoreleasePool").Send(sel("alloc")).Send(sel("init"))
	err = a.open()
	pool.Send(sel("drain"))
	if err != nil {
		return err
	}
	if err := a.loop(); !errors.Is(err, errQuit) {
		return err
	}
	return nil
}

// newCocoaApp returns the client in the state the environment asks for.
func newCocoaApp() (*cocoaApp, error) {
	a := &cocoaApp{width: 320, height: 240, ready: os.Getenv("KAGO_READY"), quit: os.Getenv("KAGO_QUIT"), changes: make(chan uint32, 8), markerAnimation: os.Getenv("KAGO_ANIMATE_MARKER") == "1"}
	if value := os.Getenv("KAGO_INITIAL_STATE"); value != "" {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return nil, err
		}
		a.state = uint32(n)
	}
	if os.Getenv("KAGO_SPLASH") == "1" {
		a.splashTicks = 15
	}
	// Titled, closable unless the client has no close request, miniaturizable and resizable.
	a.style = styleTitled | styleClosable | styleMiniaturizable | styleResizable
	if os.Getenv("KAGO_DELETE") == "none" {
		a.style &^= styleClosable
	}
	return a, nil
}

// open starts the application with a regular activation policy, opens the
// main window and makes it key.
func (a *cocoaApp) open() error {
	if err := registerClasses(a); err != nil {
		return err
	}
	a.perform = sel("performSelectorOnMainThread:withObject:waitUntilDone:")
	a.changeSel = sel("change:")
	a.app = class("NSApplication").Send(sel("sharedApplication"))
	a.app.Send(sel("setActivationPolicy:"), activationRegular)
	a.controller = class("KagoTestController").Send(sel("alloc")).Send(sel("init"))
	a.openMain(nsRect{X: 200, Y: 200, Width: float64(a.width), Height: float64(a.height)})
	a.app.Send(sel("finishLaunching"))
	a.app.Send(sel("activateIgnoringOtherApps:"), true)
	// The system may delay the timers and waits of an application it deems
	// idle (App Nap, timer coalescing); the client's frames keep their pace,
	// as an application's animation does. The activity lives as long as the
	// process.
	class("NSProcessInfo").Send(sel("processInfo")).Send(sel("beginActivityWithOptions:reason:"), uint64(activityUserInitiated|activityLatencyCritical), nsString("kago test client frames"))
	return nil
}

// loop dispatches events and runs the ticks until a handler fails, the
// window is closed or the quit file appears. Each pass drains its own
// autorelease pool, as [NSApp run] does.
func (a *cocoaApp) loop() error {
	next := time.Now().Add(tickInterval)
	var spent [4]time.Duration // dispatch, size check, tick, flush
	for a.err == nil {
		pool := class("NSAutoreleasePool").Send(sel("alloc")).Send(sel("init"))
		started := time.Now()
		a.dispatch(min(max(time.Until(next), 0), sizeInterval))
		spent[0] += time.Since(started)
		started = time.Now()
		a.checkSize()
		spent[1] += time.Since(started)
		if late := time.Since(next); a.err == nil && late >= 0 {
			if late > lateTick {
				a.reportLate(late, spent)
			}
			spent = [4]time.Duration{}
			next = time.Now().Add(tickInterval)
			started = time.Now()
			a.fail(a.tick())
			spent[2] = time.Since(started)
			started = time.Now()
			flush()
			spent[3] = time.Since(started)
		}
		pool.Send(sel("drain"))
	}
	return a.err
}

// reportLate writes a late tick and where the time since the last one
// went to stderr, which the application log shows: a pause that a
// settling check can take for stillness. A closed stderr, such as a
// launcher's that exited, ends the reports, not the client.
func (a *cocoaApp) reportLate(late time.Duration, spent [4]time.Duration) {
	if a.stderrGone {
		return
	}
	r := func(d time.Duration) time.Duration { return d.Round(time.Millisecond) }
	if _, err := fmt.Fprintf(os.Stderr, "tick %v late: dispatch %v, size %v, tick %v, flush %v\n", r(late), r(spent[0]), r(spent[1]), r(spent[2]), r(spent[3])); err != nil {
		a.stderrGone = true
	}
}

// dispatch waits up to wait for an event and sends it to its window. The
// run loop runs meanwhile, so state changes from timers are applied too.
func (a *cocoaApp) dispatch(wait time.Duration) {
	until := class("NSDate").Send(sel("dateWithTimeIntervalSinceNow:"), wait.Seconds())
	// The value of NSDefaultRunLoopMode.
	mode := nsString("kCFRunLoopDefaultMode")
	e := a.app.Send(sel("nextEventMatchingMask:untilDate:inMode:dequeue:"), eventMaskAny, until, mode, true)
	if e != 0 {
		a.app.Send(sel("sendEvent:"), e)
	}
	a.app.Send(sel("updateWindows"))
}

// fail ends the event loop with err unless it is nil or an error came first.
func (a *cocoaApp) fail(err error) {
	if err != nil && a.err == nil {
		a.err = err
	}
}

// checkSize repaints the main window when its view's size changed and
// signals idle after the first size.
func (a *cocoaApp) checkSize() {
	if a.err != nil || a.view == 0 {
		return
	}
	frame := objc.Send[nsRect](a.view, sel("frame"))
	width, height := int(math.Round(frame.Width)), int(math.Round(frame.Height))
	if a.sized && width == a.width && height == a.height {
		return
	}
	first := !a.sized
	a.sized, a.width, a.height = true, width, height
	a.draw()
	flush()
	if first {
		a.fail(a.signal("idle"))
	}
}

// closeRequest handles the close button: KAGO_DELETE=ignore keeps running.
func (a *cocoaApp) closeRequest() error {
	if os.Getenv("KAGO_DELETE") == "ignore" {
		return nil
	}
	return errClosed
}

// later asks for state after d, as a delayed key does. The timer's
// goroutine only queues the state and wakes the main thread, which
// applies it in change:.
func (a *cocoaApp) later(d time.Duration, state uint32) {
	time.AfterFunc(d, func() {
		a.changes <- state
		// performSelectorOnMainThread:withObject:waitUntilDone: may be sent from any thread.
		a.controller.Send(a.perform, a.changeSel, objc.ID(0), false)
	})
}

// drainChanges applies the queued state changes.
func (a *cocoaApp) drainChanges() {
	for {
		select {
		case state := <-a.changes:
			if a.err == nil {
				a.fail(a.changeState(state))
				flush()
			}
		default:
			return
		}
	}
}

// draw paints the state into the main window.
func (a *cocoaApp) draw() {
	if a.width <= 0 || a.height <= 0 {
		return
	}
	showImage(a.view, newImage(a.width, a.height, func(pixels []byte, stride int) {
		paintState(pixels, a.width, a.height, stride, a.state, false, a.marker)
	}))
}

func (a *cocoaApp) signal(value string) error {
	if a.ready == "" {
		return nil
	}
	return os.WriteFile(a.ready, []byte(value), 0600)
}

// changeState shows a hidden main window again and paints a state that a
// delayed key asked for.
func (a *cocoaApp) changeState(state uint32) error {
	if a.hidden {
		a.hidden = false
		a.showMain()
	}
	a.state = state
	if err := a.signal("idle"); err != nil {
		return err
	}
	if err := timeline("idle", time.Now()); err != nil {
		return err
	}
	a.draw()
	return timeline("drawn", time.Now())
}

// tick ends the client when the quit file exists, replaces the splash
// window and advances the animations.
func (a *cocoaApp) tick() error {
	if a.quit != "" {
		// #nosec G703 -- KAGO_QUIT explicitly selects this test process's quit file.
		if _, err := os.Stat(a.quit); err == nil {
			return errQuit
		}
	}
	if a.splashTicks > 0 {
		if a.splashTicks--; a.splashTicks == 0 {
			// The splash window gives way to the main window.
			a.state = 7
			a.replaceMain()
			a.draw()
		}
	}
	if a.markerAnimation {
		a.marker = !a.marker
		a.draw()
	}
	if a.animation <= 0 {
		return nil
	}
	a.animation--
	a.state = uint32(a.animation%2) + 8
	if a.animation > 0 {
		a.draw()
		return nil
	}
	// The application is idle once the last frame reached the window server.
	a.state = 7
	a.draw()
	flush()
	return a.signal("idle")
}

// NSActivityOptions of beginActivityWithOptions:reason:.
const (
	activityUserInitiated   = 0x00FFFFFF
	activityLatencyCritical = 0xFF00000000
)
