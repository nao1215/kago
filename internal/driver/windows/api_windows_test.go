//go:build windows

package windows

import (
	"runtime"
	"testing"
	"unsafe"

	win "golang.org/x/sys/windows"
)

// TestCallKeepsPointersAcrossCallbacks runs GetMessageW through value on a
// thread whose window procedure needs a deep stack for a message another
// thread sends, which Windows delivers inside GetMessageW. Go then moves
// the goroutine's stack. The MSG GetMessageW fills must not have stayed on
// the old stack: the caller would read what it held before, and the
// message Windows retrieved would be lost.
func TestCallKeepsPointersAcrossCallbacks(t *testing.T) {
	user := win.NewLazySystemDLL("user32.dll")
	register, create, send := user.NewProc("RegisterClassExW"), user.NewProc("CreateWindowExW"), user.NewProc("SendMessageW")
	defaultProc, destroy := user.NewProc("DefWindowProcW"), user.NewProc("DestroyWindow")
	// WM_USER and the message after it.
	const grow, marker = 0x0400, 0x0401
	proc := win.NewCallback(func(hwnd, msg, wparam, lparam uintptr) uintptr {
		if msg == grow {
			return uintptr(deepStack(256))
		}
		return value(defaultProc, hwnd, msg, wparam, lparam)
	})
	name, err := win.UTF16PtrFromString("kago-call-test")
	if err != nil {
		t.Fatal(err)
	}
	// WNDCLASSEXW; a class registered by an earlier run of the test stays.
	class := struct {
		size, style                        uint32
		proc                               uintptr
		classExtra, windowExtra            int32
		instance, icon, cursor, background uintptr
		menu, name                         *uint16
		smallIcon                          uintptr
	}{proc: proc, name: name}
	class.size = uint32(unsafe.Sizeof(class))
	// #nosec G103 -- RegisterClassExW reads the class it is given.
	value(register, uintptr(unsafe.Pointer(&class)))
	windows := make(chan uintptr, 1)
	got := make(chan message, 1)
	go func() {
		runtime.LockOSThread()
		// The parent HWND_MESSAGE, -3, makes a message-only window.
		// #nosec G103 -- CreateWindowExW reads the class name.
		h := value(create, 0, uintptr(unsafe.Pointer(name)), 0, 0, 0, 0, 0, 0, ^uintptr(2), 0, 0, 0)
		windows <- h
		if h == 0 {
			return
		}
		var msg message
		// #nosec G103 -- GetMessageW writes the MSG it is given.
		value(procGetMessageW, uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		value(destroy, h)
		got <- msg
	}()
	h := <-windows
	if h == 0 {
		t.Fatal("CreateWindowExW failed")
	}
	value(send, h, grow, 0, 0)
	value(procPostMessageW, h, marker, 42, 0)
	if msg := <-got; msg.message != marker || msg.wparam != 42 {
		t.Fatalf("GetMessageW returned message %#x with wparam %d, want %#x with 42", msg.message, msg.wparam, marker)
	}
}

// deepStack uses n kilobytes of stack.
func deepStack(n int) byte {
	var frame [1024]byte
	frame[n%len(frame)] = 1
	if n == 0 {
		return frame[0]
	}
	return deepStack(n-1) + frame[n%len(frame)]
}
