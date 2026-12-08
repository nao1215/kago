//go:build windows

package windows

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/nao1215/kago/internal/diag"
	win "golang.org/x/sys/windows"
)

// humanInput is the first keyboard or mouse event the low-level hooks saw
// without the injected flag: input a person or a device made, not kago.
type humanInput struct {
	device string
	detail string
	at     time.Time
}

// Error names the event, so the report shows what interrupted the run.
func (h *humanInput) Error() string {
	return fmt.Sprintf("%s input that kago did not send reached the desktop at %s (%s); the run stopped so its result does not mix with it", h.device, h.at.Format("15:04:05.000"), h.detail)
}

// monitor runs the hook thread: the low-level keyboard and mouse hooks that
// tell injected input from human input, and the window event hook that
// reports windows that were shown, hidden or destroyed and foreground
// changes. The hooks call back on this thread while it waits for messages,
// so every callback returns at once.
type monitor struct {
	thread uint32
	done   chan struct{}
	hooks  []uintptr
	events []uintptr
	// changed is called on every window event; aborted on the first human input.
	changed, aborted func()
	human            atomic.Pointer[humanInput]
	injected         atomic.Uint64
	mu               sync.Mutex
	// sequence numbers the window events; destroyed and hidden map a
	// window to the number of its last such event.
	sequence  uint64
	destroyed map[win.HWND]uint64
	hidden    map[win.HWND]uint64
}

// current is the monitor the process-wide callbacks report to; a process
// runs one Windows session at a time.
var current atomic.Pointer[monitor]

// callbacks are created once: Windows keeps a callback for the life of the process.
var callbacks = sync.OnceValues(func() ([3]uintptr, error) {
	return [3]uintptr{win.NewCallback(keyboardHook), win.NewCallback(mouseHook), win.NewCallback(windowEvent)}, nil
})

// startMonitor starts the hook thread and returns once its hooks are installed.
func startMonitor(changed, aborted func()) (*monitor, error) {
	m := &monitor{done: make(chan struct{}), changed: changed, aborted: aborted, destroyed: map[win.HWND]uint64{}, hidden: map[win.HWND]uint64{}}
	if !current.CompareAndSwap(nil, m) {
		return nil, errors.New("another Windows session runs in this process; the desktop takes one scenario at a time")
	}
	ready := make(chan error, 1)
	go m.run(ready)
	if err := <-ready; err != nil {
		<-m.done
		current.CompareAndSwap(m, nil)
		return nil, err
	}
	return m, nil
}

// run is the hook thread. It stays locked to its OS thread, whose message
// queue the hooks report through, and ends on messageQuit.
func (m *monitor) run(ready chan<- error) {
	runtime.LockOSThread()
	defer close(m.done)
	m.thread = win.GetCurrentThreadId()
	var msg message
	// The first peek creates the thread's message queue, so stop can post to it.
	// #nosec G103 -- PeekMessageW writes the MSG it is given.
	value(procPeekMessageW, uintptr(unsafe.Pointer(&msg)), 0, 0, 0, peekNoRemove)
	if err := m.install(); err != nil {
		m.uninstall()
		ready <- err
		return
	}
	ready <- nil
	for {
		// #nosec G103 -- GetMessageW writes the MSG it is given.
		r := value(procGetMessageW, uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		// 0 is messageQuit; -1 a failure, which ends the thread as well.
		if r == 0 || r == ^uintptr(0) {
			break
		}
	}
	m.uninstall()
}

func (m *monitor) install() error {
	procs, err := callbacks()
	if err != nil {
		return err
	}
	module := value(procGetModuleHandleW, 0)
	for i, kind := range []uintptr{hookKeyboard, hookMouse} {
		h, err := call(procSetWindowsHookExW, kind, procs[i], module, 0)
		if h == 0 {
			return failure("SetWindowsHookExW", err)
		}
		m.hooks = append(m.hooks, h)
	}
	for _, span := range [][2]uintptr{{eventForeground, eventForeground}, {eventDestroy, eventHide}} {
		h, err := call(procSetWinEventHook, span[0], span[1], 0, procs[2], 0, 0, eventOutOfProc|eventSkipOwn)
		if h == 0 {
			return failure("SetWinEventHook", err)
		}
		m.events = append(m.events, h)
	}
	return nil
}

func (m *monitor) uninstall() {
	for _, h := range m.hooks {
		value(procUnhookWindowsHookEx, h)
	}
	for _, h := range m.events {
		value(procUnhookWinEvent, h)
	}
	m.hooks, m.events = nil, nil
}

// stop ends the hook thread and waits for it to remove its hooks.
func (m *monitor) stop() {
	if value(procPostThreadMessageW, uintptr(m.thread), messageQuit, 0, 0) != 0 {
		<-m.done
	}
	current.CompareAndSwap(m, nil)
}

// keyboardHook is the low-level keyboard hook procedure.
func keyboardHook(code, wparam, lparam uintptr) uintptr {
	if m := current.Load(); m != nil && action(code) {
		// #nosec G103 -- lparam points to the KBDLLHOOKSTRUCT of this call.
		info := **(**keyboardHookInfo)(unsafe.Pointer(&lparam))
		m.observe(info.flags&keyInjected != 0, "keyboard", fmt.Sprintf("virtual key %#02x, message %#04x", info.vk, wparam))
	}
	return value(procCallNextHookEx, 0, code, wparam, lparam)
}

// action reports a hook code that carries an event: zero or more, as a
// signed int.
func action(code uintptr) bool { return code>>31&1 == 0 }

// mouseHook is the low-level mouse hook procedure.
func mouseHook(code, wparam, lparam uintptr) uintptr {
	if m := current.Load(); m != nil && action(code) {
		// #nosec G103 -- lparam points to the MSLLHOOKSTRUCT of this call.
		info := **(**mouseHookInfo)(unsafe.Pointer(&lparam))
		m.observe(info.flags&mouseInjected != 0, "mouse", fmt.Sprintf("message %#04x at (%d, %d)", wparam, info.pt.x, info.pt.y))
	}
	return value(procCallNextHookEx, 0, code, wparam, lparam)
}

// observe counts injected events and records the first human one.
func (m *monitor) observe(injected bool, device, detail string) {
	if injected {
		m.injected.Add(1)
		return
	}
	if m.human.CompareAndSwap(nil, &humanInput{device: device, detail: detail, at: time.Now()}) {
		m.aborted()
	}
}

// interrupted returns the human input that ended the session, nil when none came.
func (m *monitor) interrupted() error {
	if h := m.human.Load(); h != nil {
		return diag.HumanInput.Errorf("%w", h)
	}
	return nil
}

// windowEvent is the window event hook procedure. It records windows that
// were destroyed or hidden; a shown window is no longer hidden.
func windowEvent(_, event, hwnd, object, child, _, _ uintptr) uintptr {
	m := current.Load()
	// The object and child IDs are signed 32-bit values; the window itself is 0 and 0.
	// #nosec G115 -- The IDs are 32-bit values widened to the argument size.
	if m == nil || uint32(object) != objectWindow || uint32(child) != 0 {
		return 0
	}
	h := win.HWND(hwnd)
	m.mu.Lock()
	m.sequence++
	switch event {
	case eventDestroy:
		m.destroyed[h] = m.sequence
	case eventHide:
		m.hidden[h] = m.sequence
	case eventShow:
		delete(m.hidden, h)
	}
	m.mu.Unlock()
	m.changed()
	return 0
}

// mark returns the number of the last window event, so destroyedSince can
// tell a window destroyed later from one destroyed before.
func (m *monitor) mark() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sequence
}

// destroyedSince reports whether h was destroyed after the event numbered
// since, which also covers a handle Windows reused for a new window.
func (m *monitor) destroyedSince(h win.HWND, since uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.destroyed[h] > since
}

// hiddenCount reports how many windows were hidden and not shown again.
func (m *monitor) hiddenCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.hidden)
}
