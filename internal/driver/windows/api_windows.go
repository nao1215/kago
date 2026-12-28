//go:build windows

package windows

import (
	"errors"
	"fmt"
	"unsafe"

	win "golang.org/x/sys/windows"
)

// The Win32 functions kago calls that golang.org/x/sys/windows does not
// wrap. Declarations, structures and constants are written by hand from the
// Win32 documentation.
var (
	user32   = win.NewLazySystemDLL("user32.dll")
	gdi32    = win.NewLazySystemDLL("gdi32.dll")
	kernel32 = win.NewLazySystemDLL("kernel32.dll")
	shcore   = win.NewLazySystemDLL("shcore.dll")

	procAdjustWindowRectExForDpi      = user32.NewProc("AdjustWindowRectExForDpi")
	procAttachThreadInput             = user32.NewProc("AttachThreadInput")
	procBringWindowToTop              = user32.NewProc("BringWindowToTop")
	procBlockInput                    = user32.NewProc("BlockInput")
	procCallNextHookEx                = user32.NewProc("CallNextHookEx")
	procClientToScreen                = user32.NewProc("ClientToScreen")
	procGetClientRect                 = user32.NewProc("GetClientRect")
	procGetAsyncKeyState              = user32.NewProc("GetAsyncKeyState")
	procGetCursorPos                  = user32.NewProc("GetCursorPos")
	procGetDC                         = user32.NewProc("GetDC")
	procGetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	procGetKeyState                   = user32.NewProc("GetKeyState")
	procGetMenu                       = user32.NewProc("GetMenu")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	procGetWindow                     = user32.NewProc("GetWindow")
	procGetWindowLongPtrW             = user32.NewProc("GetWindowLongPtrW")
	procGetWindowRect                 = user32.NewProc("GetWindowRect")
	procInternalGetWindowText         = user32.NewProc("InternalGetWindowText")
	procIsIconic                      = user32.NewProc("IsIconic")
	procIsWindowEnabled               = user32.NewProc("IsWindowEnabled")
	procMapVirtualKeyW                = user32.NewProc("MapVirtualKeyW")
	procMonitorFromPoint              = user32.NewProc("MonitorFromPoint")
	procPeekMessageW                  = user32.NewProc("PeekMessageW")
	procPostMessageW                  = user32.NewProc("PostMessageW")
	procPostThreadMessageW            = user32.NewProc("PostThreadMessageW")
	procPrintWindow                   = user32.NewProc("PrintWindow")
	procReleaseDC                     = user32.NewProc("ReleaseDC")
	procSendInput                     = user32.NewProc("SendInput")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetWindowPos                  = user32.NewProc("SetWindowPos")
	procSetWindowsHookExW             = user32.NewProc("SetWindowsHookExW")
	procSetWinEventHook               = user32.NewProc("SetWinEventHook")
	procUnhookWindowsHookEx           = user32.NewProc("UnhookWindowsHookEx")
	procUnhookWinEvent                = user32.NewProc("UnhookWinEvent")
	procVkKeyScanW                    = user32.NewProc("VkKeyScanW")
	procOpenClipboard                 = user32.NewProc("OpenClipboard")
	procCloseClipboard                = user32.NewProc("CloseClipboard")
	procEmptyClipboard                = user32.NewProc("EmptyClipboard")
	procSetClipboardData              = user32.NewProc("SetClipboardData")
	procRegisterClipboardFormatW      = user32.NewProc("RegisterClipboardFormatW")
	procBitBlt                        = gdi32.NewProc("BitBlt")
	procCreateCompatibleDC            = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection              = gdi32.NewProc("CreateDIBSection")
	procDeleteDC                      = gdi32.NewProc("DeleteDC")
	procDeleteObject                  = gdi32.NewProc("DeleteObject")
	procGdiFlush                      = gdi32.NewProc("GdiFlush")
	procSelectObject                  = gdi32.NewProc("SelectObject")
	procGetTickCount                  = kernel32.NewProc("GetTickCount")
	procGlobalAlloc                   = kernel32.NewProc("GlobalAlloc")
	procGlobalFree                    = kernel32.NewProc("GlobalFree")
	procGlobalLock                    = kernel32.NewProc("GlobalLock")
	procGlobalUnlock                  = kernel32.NewProc("GlobalUnlock")
	procRtlMoveMemory                 = kernel32.NewProc("RtlMoveMemory")
	procK32GetProcessMemoryInfo       = kernel32.NewProc("K32GetProcessMemoryInfo")
	procGetModuleHandleW              = kernel32.NewProc("GetModuleHandleW")
	procGetDpiForMonitor              = shcore.NewProc("GetDpiForMonitor")
)

// Constants of the functions above.
const (
	inputMouse    = 0
	inputKeyboard = 1

	keyExtended = 0x0001
	keyUp       = 0x0002
	keyUnicode  = 0x0004

	mouseMove       = 0x0001
	mouseLeftDown   = 0x0002
	mouseLeftUp     = 0x0004
	mouseRightDown  = 0x0008
	mouseRightUp    = 0x0010
	mouseMiddleDown = 0x0020
	mouseMiddleUp   = 0x0040
	mouseWheel      = 0x0800
	mouseVirtual    = 0x4000
	mouseAbsolute   = 0x8000
	wheelDelta      = 120

	metricVirtualX      = 76
	metricVirtualY      = 77
	metricVirtualWidth  = 78
	metricVirtualHeight = 79

	hookKeyboard  = 13
	hookMouse     = 14
	keyInjected   = 0x10
	mouseInjected = 0x01

	messageQuit  = 0x0012
	messageClose = 0x0010

	eventForeground = 0x0003
	eventDestroy    = 0x8001
	eventShow       = 0x8002
	eventHide       = 0x8003
	eventOutOfProc  = 0x0000
	eventSkipOwn    = 0x0002
	objectWindow    = 0

	styleIndex    = -16
	exStyleIndex  = -20
	ownerRelation = 4

	positionNoZOrder  = 0x0004
	positionNoActive  = 0x0010
	positionNoOwnerZ  = 0x0200
	positionAsync     = 0x4000
	printClientOnly   = 0x1
	printFullContent  = 0x2
	copySource        = 0x00CC0020
	copyLayered       = 0x40000000
	scanFromVirtual   = 0
	awarenessPerMonV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 is (HANDLE)-4.
	peekNoRemove      = 0
	monitorPrimary    = 1 // MONITOR_DEFAULTTOPRIMARY
	effectiveDPI      = 0 // MDT_EFFECTIVE_DPI
)

// keyboardInput is KEYBDINPUT.
type keyboardInput struct {
	vk, scan    uint16
	flags, time uint32
	extra       uintptr
}

// mouseInput is MOUSEINPUT, the largest member of INPUT's union.
type mouseInput struct {
	dx, dy            int32
	data, flags, time uint32
	extra             uintptr
}

// input is INPUT: a type and the union, which keyboardInput overlays.
type input struct {
	kind  uint32
	mouse mouseInput
}

// keyEvent builds a keyboard INPUT.
func keyEvent(vk, scan uint16, flags uint32) input {
	in := input{kind: inputKeyboard}
	// #nosec G103 -- KEYBDINPUT overlays the start of INPUT's union, which mouseInput spans.
	*(*keyboardInput)(unsafe.Pointer(&in.mouse)) = keyboardInput{vk: vk, scan: scan, flags: flags}
	return in
}

// keyboard returns the keyboard fields of a keyboard INPUT.
func (in *input) keyboard() keyboardInput {
	// #nosec G103 -- KEYBDINPUT overlays the start of INPUT's union.
	return *(*keyboardInput)(unsafe.Pointer(&in.mouse))
}

type point struct{ x, y int32 }

// message is MSG.
type message struct {
	hwnd    uintptr
	message uint32
	wparam  uintptr
	lparam  uintptr
	time    uint32
	pt      point
	private uint32
}

// keyboardHookInfo is KBDLLHOOKSTRUCT; kago reads the key and the flags.
type keyboardHookInfo struct {
	vk    uint32
	_     uint32
	flags uint32
	_     uint32
	_     uintptr
}

// mouseHookInfo is MSLLHOOKSTRUCT; kago reads the position and the flags.
type mouseHookInfo struct {
	pt    point
	_     uint32
	flags uint32
	_     uint32
	_     uintptr
}

// bitmapHeader is BITMAPINFOHEADER followed by the one RGBQUAD of BITMAPINFO.
type bitmapHeader struct {
	size                 uint32
	width, height        int32
	planes, bits         uint16
	compression, image   uint32
	xPerMeter, yPerMeter int32
	used, important      uint32
	colors               [1]uint32
}

// memoryCounters is PROCESS_MEMORY_COUNTERS.
type memoryCounters struct {
	cb                         uint32
	faults                     uint32
	peakWorkingSet, workingSet uintptr
	peakPaged, paged           uintptr
	peakNonPaged, nonPaged     uintptr
	pagefile, peakPagefile     uintptr
}

// call invokes proc and returns its result and the thread's last error,
// which means something only when the result reports a failure.
//
// call, value and check move what their pointer arguments point to onto
// the heap, as LazyProc.Call does. A pointer to a stack variable would
// otherwise stay with the old stack when a window procedure or hook that
// Windows calls back during the call grows the goroutine's stack: Windows
// would write into freed memory and the caller would read stale data, such
// as GetMessageW leaving the previous MSG in place.
//
//go:uintptrescapes
func call(proc *win.LazyProc, args ...uintptr) (uintptr, error) {
	r, _, err := proc.Call(args...)
	return r, err
}

// value invokes proc whose result is its answer, such as a metric, a
// handle the caller checks or a function documented never to fail.
//
//go:uintptrescapes
func value(proc *win.LazyProc, args ...uintptr) uintptr {
	r, _, _ := proc.Call(args...)
	return r
}

// check returns nil when proc succeeded, reporting a zero result as a failure.
//
//go:uintptrescapes
func check(proc *win.LazyProc, args ...uintptr) error {
	r, err := call(proc, args...)
	if r != 0 {
		return nil
	}
	return failure(proc.Name, err)
}

// failure names a failed function and its last error.
func failure(name string, err error) error {
	var errno win.Errno
	if errors.As(err, &errno) && errno == 0 {
		return fmt.Errorf("%s failed", name)
	}
	return fmt.Errorf("%s: %w", name, err)
}

// metric reads a system metric, a signed 32-bit value.
func metric(index int) int {
	// #nosec G115 -- GetSystemMetrics returns an int.
	return int(int32(value(procGetSystemMetrics, uintptr(index))))
}

// tickCount is the system's millisecond clock, which stamps input events.
func tickCount() uint32 {
	// #nosec G115 -- GetTickCount returns a DWORD.
	return uint32(value(procGetTickCount))
}
