//go:build windows

package windows

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/nao1215/kago/internal/driver/internal/kit"
	win "golang.org/x/sys/windows"
)

// sender injects input on one locked thread. With blocking it calls
// BlockInput first, so the keyboard and mouse reach no application while
// the session runs; Windows lets only the thread that blocked input send it
// and unblock it, and unblocks it when that thread ends. The sender records
// the keys and buttons it holds down, so every exit path can release them.
type sender struct {
	// thread is the input thread's ID.
	thread uint32
	work   chan func()
	// quit ends the thread. work stays open, as human input can ask for a
	// release while the session closes.
	quit     chan struct{}
	done     chan struct{}
	blocking bool
	// stuck is set from a call given up until the thread finishes one.
	stuck atomic.Bool
	// held lists the virtual keys and button masks pressed and not
	// released; only the sender's thread touches it.
	held []heldInput
	// attached is the thread the input thread is attached to, 0 for none;
	// only the sender's thread touches it.
	attached uint32
}

// heldInput is a key or mouse button kago pressed.
type heldInput struct {
	mouse bool
	// code is the virtual key, or the button's down flag.
	code uint32
	scan uint16
	// extended keys need keyExtended on release as on press.
	extended bool
}

// startSender starts the input thread and returns once it runs, with input
// blocked when blocking is set.
func startSender(blocking bool) (*sender, error) {
	s := &sender{work: make(chan func()), quit: make(chan struct{}), done: make(chan struct{}), blocking: blocking}
	ready := make(chan error, 1)
	go s.run(ready)
	if err := <-ready; err != nil {
		<-s.done
		return nil, err
	}
	return s, nil
}

// run is the input thread. It never unlocks its OS thread, so the thread
// ends with the goroutine and Windows lifts a block it left.
func (s *sender) run(ready chan<- error) {
	runtime.LockOSThread()
	defer close(s.done)
	s.thread = win.GetCurrentThreadId()
	if s.blocking {
		if err := check(procBlockInput, 1); err != nil {
			ready <- fmt.Errorf("--block-input: %w", err)
			return
		}
	}
	ready <- nil
	for running := true; running; {
		select {
		case f := <-s.work:
			f()
		case <-s.quit:
			running = false
		}
	}
	// What is left held is released whatever the result; nobody waits for it.
	if errors.Join(s.detach(), s.releaseAll()) != nil || s.blocking {
		value(procBlockInput, 0)
	}
}

// answerGrace is how long past its deadline a call on the input thread is
// waited for: one that watches the deadline itself, as a fence does, then
// says what it waited for, and held keys are released after a step that ran
// out of time.
const answerGrace = 2 * time.Second

// do runs f on the input thread and returns its error, or
// kit.ErrNoAnswer once answerGrace passed after the end of ctx. A window
// whose thread reads no messages holds up SetForegroundWindow for as long:
// one that slept for 20 s kept kago for 18.5 s (windows-2025, 2026-12-24),
// and one that hangs would keep it for good. An abandoned f still runs to
// its end, so it must not write to what its caller reads after an error.
// While the thread is stuck in one, later calls past their deadline get no
// grace, so what a step does to clean up adds nothing to its time; stop
// releases what is still held.
func (s *sender) do(ctx context.Context, f func() error) error {
	result := make(chan error, 1)
	work, expired := s.work, ctx.Done()
	var late <-chan struct{}
	giveUp := func() error {
		s.stuck.Store(true)
		return fmt.Errorf("%w: a window that reads no messages holds up kago's input thread: %w", kit.ErrNoAnswer, ctx.Err())
	}
	for {
		select {
		case work <- func() {
			err := f()
			s.stuck.Store(false)
			result <- err
		}:
			work = nil
		case err := <-result:
			return err
		case <-s.done:
			// The thread ends only between two calls.
			select {
			case err := <-result:
				return err
			default:
				return errors.New("the input thread ended")
			}
		case <-expired:
			if s.stuck.Load() {
				return giveUp()
			}
			expired = nil
			grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), answerGrace)
			defer cancel()
			late = grace.Done()
		case <-late:
			return giveUp()
		}
	}
}

// stop releases every held key and button, lifts a block and ends the
// thread. The session stopped the application before, which frees a call
// that waited for its window; a thread another program's window still holds
// up is given up.
func (s *sender) stop() {
	close(s.quit)
	ctx, cancel := context.WithTimeout(context.Background(), answerGrace)
	defer cancel()
	select {
	case <-s.done:
	case <-ctx.Done():
	}
}

// send injects events in one SendInput call, so no other input interleaves
// with them, and records what they leave held. Windows inserts fewer events
// than asked when another process's window blocks them (UIPI) or input is
// blocked from another thread.
func (s *sender) send(events []input) error {
	if len(events) == 0 {
		return nil
	}
	// #nosec G103 -- SendInput reads len(events) INPUT structures of the given size.
	n, err := call(procSendInput, uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])), unsafe.Sizeof(events[0]))
	for _, e := range events[:min(int(n), len(events))] {
		s.track(e)
	}
	if int(n) != len(events) {
		return errors.Join(failure(fmt.Sprintf("SendInput inserted %d of %d events", n, len(events)), err), s.releaseAll())
	}
	return nil
}

// attach attaches the input thread to thread, the thread of the window
// that reads the input, and keeps it attached until detach or an attach to
// another thread. Windows resets the key state GetKeyState reports on every
// AttachThreadInput call, to the keys down at that moment: a call while the
// application has key messages left to read makes it read them against the
// wrong state, such as a chord's key without the modifier sent before it.
// Callers therefore attach before they send input and detach only after a
// fence, when no input kago sent is unread.
func (s *sender) attach(thread uint32) error {
	if thread == s.attached || thread == s.thread {
		return nil
	}
	if err := s.detach(); err != nil {
		return err
	}
	if err := check(procAttachThreadInput, uintptr(s.thread), uintptr(thread), 1); err != nil {
		return err
	}
	s.attached = thread
	return nil
}

// detach ends the attachment attach made, if any.
func (s *sender) detach() error {
	if s.attached == 0 {
		return nil
	}
	thread := s.attached
	s.attached = 0
	return check(procAttachThreadInput, uintptr(s.thread), uintptr(thread), 0)
}

// track records a press and forgets its release.
func (s *sender) track(e input) {
	var h heldInput
	var up bool
	if e.kind == inputKeyboard {
		k := e.keyboard()
		if k.flags&keyUnicode != 0 {
			return
		}
		h = heldInput{code: uint32(k.vk), scan: k.scan, extended: k.flags&keyExtended != 0}
		up = k.flags&keyUp != 0
	} else {
		down, isUp := buttonFlags(e.mouse.flags)
		if down == 0 && isUp == 0 {
			return
		}
		h, up = heldInput{mouse: true, code: max(down, isUp>>1)}, isUp != 0
	}
	matches := func(o heldInput) bool { return o.mouse == h.mouse && o.code == h.code }
	if up {
		s.held = slices.DeleteFunc(s.held, matches)
	} else if !slices.ContainsFunc(s.held, matches) {
		s.held = append(s.held, h)
	}
}

// buttonFlags splits mouse flags into a button's down flag and up flag.
func buttonFlags(flags uint32) (down, up uint32) {
	for _, pair := range [][2]uint32{{mouseLeftDown, mouseLeftUp}, {mouseRightDown, mouseRightUp}, {mouseMiddleDown, mouseMiddleUp}} {
		if flags&pair[0] != 0 {
			down = pair[0]
		}
		if flags&pair[1] != 0 {
			up = pair[1]
		}
	}
	return down, up
}

// releaseAll releases every held key and button in reverse order of pressing.
func (s *sender) releaseAll() error {
	if len(s.held) == 0 {
		return nil
	}
	events := make([]input, 0, len(s.held))
	for _, h := range slices.Backward(s.held) {
		if h.mouse {
			events = append(events, input{kind: inputMouse, mouse: mouseInput{flags: h.code << 1}})
			continue
		}
		flags := uint32(keyUp)
		if h.extended {
			flags |= keyExtended
		}
		// #nosec G115 -- Virtual keys are below 256.
		events = append(events, keyEvent(uint16(h.code), h.scan, flags))
	}
	s.held = nil
	// #nosec G103 -- SendInput reads len(events) INPUT structures of the given size.
	n, err := call(procSendInput, uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])), unsafe.Sizeof(events[0]))
	if int(n) != len(events) {
		return failure("SendInput released "+fmt.Sprint(n)+" of "+fmt.Sprint(len(events))+" held keys and buttons", err)
	}
	return nil
}
