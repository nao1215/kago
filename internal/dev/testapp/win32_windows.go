//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"time"
	"unsafe"

	win "golang.org/x/sys/windows"
)

// The Win32 functions the test client calls, declared by hand from the
// Win32 documentation.
var (
	user32 = win.NewLazySystemDLL("user32.dll")
	gdi32  = win.NewLazySystemDLL("gdi32.dll")

	procAdjustWindowRectEx = user32.NewProc("AdjustWindowRectEx")
	procBeginPaint         = user32.NewProc("BeginPaint")
	procClientToScreen     = user32.NewProc("ClientToScreen")
	procCreateWindowExW    = user32.NewProc("CreateWindowExW")
	procDefWindowProcW     = user32.NewProc("DefWindowProcW")
	procDestroyWindow      = user32.NewProc("DestroyWindow")
	procDispatchMessageW   = user32.NewProc("DispatchMessageW")
	procEndPaint           = user32.NewProc("EndPaint")
	procGetClientRect      = user32.NewProc("GetClientRect")
	procGetKeyState        = user32.NewProc("GetKeyState")
	procGetMessageTime     = user32.NewProc("GetMessageTime")
	procGetMessageW        = user32.NewProc("GetMessageW")
	procInvalidateRect     = user32.NewProc("InvalidateRect")
	procPostQuitMessage    = user32.NewProc("PostQuitMessage")
	procPostThreadMessageW = user32.NewProc("PostThreadMessageW")
	procRegisterClassExW   = user32.NewProc("RegisterClassExW")
	procScreenToClient     = user32.NewProc("ScreenToClient")
	procSetTimer           = user32.NewProc("SetTimer")
	procSetWindowPos       = user32.NewProc("SetWindowPos")
	procSetWindowTextW     = user32.NewProc("SetWindowTextW")
	procShowWindow         = user32.NewProc("ShowWindow")
	procTranslateMessage   = user32.NewProc("TranslateMessage")
	procUpdateWindow       = user32.NewProc("UpdateWindow")
	procSetDIBitsToDevice  = gdi32.NewProc("SetDIBitsToDevice")
)

// Window messages, styles and show commands the client uses.
const (
	wmDestroy     = 0x0002
	wmPaint       = 0x000F
	wmClose       = 0x0010
	wmKeyDown     = 0x0100
	wmKeyUp       = 0x0101
	wmChar        = 0x0102
	wmSysKeyDown  = 0x0104
	wmSysKeyUp    = 0x0105
	wmTimer       = 0x0113
	wmMouseMove   = 0x0200
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
	wmRButtonDown = 0x0204
	wmRButtonUp   = 0x0205
	wmMButtonDown = 0x0207
	wmMButtonUp   = 0x0208
	wmMouseWheel  = 0x020A
	// wmChange carries a delayed state change to the loop.
	wmChange = 0x8000

	styleOverlapped = 0x00CF0000
	styleDialog     = 0x00C80000
	stylePopup      = 0x80000000
	exNoActivate    = 0x08000000
	exToolWindow    = 0x00000080
	useDefault      = 0x80000000

	showHide         = 0
	showNormal       = 1
	showNoActivate   = 4
	positionNoZOrder = 0x0004
	positionNoMove   = 0x0002
)

type winPoint struct{ x, y int32 }

// windowClass is WNDCLASSEXW.
type windowClass struct {
	size, style            uint32
	proc                   uintptr
	classExtra, windowExtr int32
	instance, icon, cursor uintptr
	background             uintptr
	menu, name             *uint16
	smallIcon              uintptr
}

// winMessage is MSG.
type winMessage struct {
	hwnd    uintptr
	message uint32
	wparam  uintptr
	lparam  uintptr
	time    uint32
	pt      winPoint
	private uint32
}

// paintInfo is PAINTSTRUCT.
type paintInfo struct {
	dc               uintptr
	erase            int32
	area             win.Rect
	restore, include int32
	reserved         [32]byte
}

// dibHeader is BITMAPINFOHEADER with the one RGBQUAD of BITMAPINFO.
type dibHeader struct {
	size                 uint32
	width, height        int32
	planes, bits         uint16
	compression, image   uint32
	xPerMeter, yPerMeter int32
	used, important      uint32
	colors               [1]uint32
}

// w32 calls proc. Like LazyProc.Call, it moves what its pointer arguments
// point to onto the heap: the window procedure runs inside GetMessageW for
// a message another thread sends, such as kago's PrintWindow, and when it
// grows the goroutine's stack, a MSG left on the old stack received the
// next message while the loop dispatched the previous one again. A click's
// release then arrived as a second press, or a key's release as a second
// character.
//
//go:uintptrescapes
func w32(proc *win.LazyProc, args ...uintptr) uintptr {
	r, _, _ := proc.Call(args...)
	return r
}

// w32App is the Win32 test client. It reads the environment variables and
// files of the X11 client and paints the same colours by state, without
// text. Windows calls its window procedure on the locked main thread.
type w32App struct {
	thread                     uint32
	class                      *uint16
	main, secondary, popup     win.HWND
	secondaryColor             uint32
	state                      uint32
	pressed, hidden, replacing bool
	marker, markerAnimation    bool
	animation, startupTicks    int
	text                       string
	surrogate                  uint16
	ready, quit                string
	ballast                    [][]byte
	err                        error
}

// app is the client the window procedure reaches.
var app *w32App

// runWin32 runs the client on the interactive desktop.
func runWin32() error {
	runtime.LockOSThread()
	app = &w32App{thread: win.GetCurrentThreadId(), ready: os.Getenv("KAGO_READY"), quit: os.Getenv("KAGO_QUIT"), markerAnimation: os.Getenv("KAGO_ANIMATE_MARKER") == "1"}
	a := app
	if value := os.Getenv("KAGO_INITIAL_STATE"); value != "" {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return err
		}
		a.state = uint32(n)
	}
	if os.Getenv("KAGO_SPLASH") == "1" {
		a.startupTicks = 15
	}
	class, err := win.UTF16PtrFromString("kago-testapp")
	if err != nil {
		return err
	}
	a.class = class
	wc := windowClass{proc: win.NewCallback(windowProc), name: class}
	wc.size = uint32(unsafe.Sizeof(wc))
	// #nosec G103 -- RegisterClassExW reads the class it is given.
	if w32(procRegisterClassExW, uintptr(unsafe.Pointer(&wc))) == 0 {
		return errors.New("RegisterClassExW failed")
	}
	if a.main, err = a.open("kago main", styleOverlapped, 0, 0, clientSize(320, 240), nil); err != nil {
		return err
	}
	if err := a.signal("idle"); err != nil {
		return err
	}
	w32(procSetTimer, 0, 0, 30, 0)
	return a.loop()
}

// clientSize is a width and height of a client area.
func clientSize(width, height int32) [2]int32 { return [2]int32{width, height} }

// open creates and shows a window whose client area is size, at the client
// origin at of the main window when at is not nil.
func (a *w32App) open(title string, style, exStyle uintptr, owner win.HWND, size [2]int32, at *winPoint) (win.HWND, error) {
	frame := win.Rect{Right: size[0], Bottom: size[1]}
	x, y := uintptr(useDefault), uintptr(useDefault)
	if style&stylePopup == 0 {
		// #nosec G103 -- AdjustWindowRectEx updates the RECT it is given.
		w32(procAdjustWindowRectEx, uintptr(unsafe.Pointer(&frame)), style, 0, exStyle)
	}
	if at != nil {
		// #nosec G115 -- A negative coordinate reaches CreateWindowExW sign-extended.
		x, y = uintptr(at.x+frame.Left), uintptr(at.y+frame.Top)
	}
	name, err := win.UTF16PtrFromString(title)
	if err != nil {
		return 0, err
	}
	// #nosec G103 G115 -- CreateWindowExW reads the class and title strings; frame sizes are positive.
	h := w32(procCreateWindowExW, exStyle, uintptr(unsafe.Pointer(a.class)), uintptr(unsafe.Pointer(name)), style, x, y, uintptr(frame.Right-frame.Left), uintptr(frame.Bottom-frame.Top), uintptr(owner), 0, 0, 0)
	if h == 0 {
		return 0, fmt.Errorf("CreateWindowExW %q failed", title)
	}
	show := uintptr(showNormal)
	if exStyle&exNoActivate != 0 {
		show = showNoActivate
	}
	w32(procShowWindow, h, show)
	w32(procUpdateWindow, h)
	return win.HWND(h), nil
}

// loop dispatches messages until the main window closes or a handler
// fails. The thread timer and delayed changes arrive without a window.
func (a *w32App) loop() error {
	var msg winMessage
	for {
		// #nosec G103 -- GetMessageW writes the MSG it is given.
		r := w32(procGetMessageW, uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if r == 0 || r == ^uintptr(0) {
			return a.err
		}
		switch {
		case msg.hwnd == 0 && msg.message == wmTimer:
			a.fail(a.tick())
		case msg.hwnd == 0 && msg.message == wmChange:
			// #nosec G115 -- The parameter carries a state number.
			a.fail(a.change(uint32(msg.wparam)))
		default:
			// #nosec G103 -- TranslateMessage and DispatchMessageW read the MSG.
			w32(procTranslateMessage, uintptr(unsafe.Pointer(&msg)))
			// #nosec G103 -- TranslateMessage and DispatchMessageW read the MSG.
			w32(procDispatchMessageW, uintptr(unsafe.Pointer(&msg)))
		}
		if a.err != nil {
			return a.err
		}
	}
}

// fail records the first error and ends the loop.
func (a *w32App) fail(err error) {
	if err != nil && a.err == nil {
		a.err = err
		w32(procPostQuitMessage, 1)
	}
}

// windowProc is the window procedure of every window of the client.
func windowProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	a, h := app, win.HWND(hwnd)
	switch msg {
	case wmPaint:
		a.fail(a.paint(h))
		return 0
	case wmClose:
		return a.closeRequested(h)
	case wmDestroy:
		if h == a.main && !a.replacing {
			w32(procPostQuitMessage, 0)
		}
		return 0
	case wmKeyDown, wmSysKeyDown, wmKeyUp, wmSysKeyUp:
		a.fail(a.keyEvent(h, wparam, msg == wmKeyDown || msg == wmSysKeyDown))
		// F10 without alt is a system key whose default opens the menu
		// loop, which would then take the next key; the client handles it.
		// Bit 29 of lparam is set while alt is down, as for alt-f4.
		if (msg == wmSysKeyDown || msg == wmSysKeyUp) && lparam&(1<<29) == 0 {
			return 0
		}
	case wmChar:
		// #nosec G115 -- WM_CHAR carries one UTF-16 unit.
		a.fail(a.char(h, uint16(wparam)))
		return 0
	case wmLButtonDown, wmLButtonUp, wmRButtonDown, wmRButtonUp, wmMButtonDown, wmMButtonUp:
		a.fail(a.button(h, msg, lparam))
		return 0
	case wmMouseMove:
		a.fail(a.motion(h, lparam))
		return 0
	case wmMouseWheel:
		a.fail(a.wheel(h, wparam, lparam))
		return 0
	}
	return w32(procDefWindowProcW, hwnd, msg, wparam, lparam)
}

// closeRequested ends the client when its main window is asked to close,
// with the status KAGO_CLOSE_STATUS names, unless KAGO_DELETE=ignore; a
// second window asked to close is destroyed.
func (a *w32App) closeRequested(h win.HWND) uintptr {
	switch {
	case h == a.secondary:
		a.fail(a.closeSecondary())
	case h != a.main:
	case os.Getenv("KAGO_DELETE") == "ignore":
	default:
		if code := os.Getenv("KAGO_CLOSE_STATUS"); code != "" {
			status, err := strconv.Atoi(code)
			if err != nil {
				a.fail(err)
				return 0
			}
			os.Exit(status)
		}
		w32(procDestroyWindow, uintptr(h))
	}
	return 0
}

// paint draws the window's state with SetDIBitsToDevice: the main window
// as paintState does, a second window as paintDialog, the popup green.
func (a *w32App) paint(h win.HWND) error {
	var ps paintInfo
	// #nosec G103 -- BeginPaint fills the PAINTSTRUCT it is given.
	dc := w32(procBeginPaint, uintptr(h), uintptr(unsafe.Pointer(&ps)))
	// #nosec G103 -- EndPaint reads the PAINTSTRUCT BeginPaint filled.
	defer w32(procEndPaint, uintptr(h), uintptr(unsafe.Pointer(&ps)))
	var r win.Rect
	// #nosec G103 -- GetClientRect writes the RECT it is given.
	w32(procGetClientRect, uintptr(h), uintptr(unsafe.Pointer(&r)))
	width, height := int(r.Right), int(r.Bottom)
	if width <= 0 || height <= 0 {
		return nil
	}
	pixels := make([]byte, width*height*4)
	switch h {
	case a.main:
		paintState(pixels, width, height, 4*width, a.state, false, a.marker)
	case a.secondary:
		paintDialog(pixels, width, height, 4*width, a.secondaryColor)
	default:
		fill(pixels, width, height, 4*width, 0, 0, width, height, 0x27ae60)
	}
	header := dibHeader{size: 40, width: r.Right, height: -r.Bottom, planes: 1, bits: 32}
	// #nosec G103 -- SetDIBitsToDevice reads width*height pixels and the header.
	if w32(procSetDIBitsToDevice, dc, 0, 0, uintptr(width), uintptr(height), 0, 0, 0, uintptr(height), uintptr(unsafe.Pointer(&pixels[0])), uintptr(unsafe.Pointer(&header)), 0) == 0 {
		return errors.New("SetDIBitsToDevice failed")
	}
	return nil
}

// redraw paints h now, so the change is on screen when redraw returns.
func redraw(h win.HWND) {
	if h == 0 {
		return
	}
	w32(procInvalidateRect, uintptr(h), 0, 0)
	w32(procUpdateWindow, uintptr(h))
}

func (a *w32App) signal(value string) error {
	if a.ready == "" {
		return nil
	}
	return os.WriteFile(a.ready, []byte(value), 0600)
}

// tick runs every 30 ms: the quit file, the splash, the marker animation
// and the state animation.
func (a *w32App) tick() error {
	// KAGO_QUIT names a file whose creation asks for a clean exit.
	if _, err := os.Stat(a.quit); a.quit != "" && err == nil {
		w32(procPostQuitMessage, 0)
		return nil
	}
	if a.startupTicks > 0 {
		if a.startupTicks--; a.startupTicks == 0 {
			return a.replaceMain()
		}
	}
	if a.markerAnimation {
		a.marker = !a.marker
		redraw(a.main)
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
	redraw(a.main)
	return nil
}

// replaceMain destroys the main window and opens a new one in state 7, like
// an application whose splash window gives way to its main window.
func (a *w32App) replaceMain() error {
	a.replacing = true
	w32(procDestroyWindow, uintptr(a.main))
	a.replacing = false
	a.state = 7
	var err error
	a.main, err = a.open("kago main", styleOverlapped, 0, 0, clientSize(320, 240), nil)
	return err
}

// later posts a state change to the loop after delay, as the end of a
// delayed redraw.
func (a *w32App) later(delay time.Duration, state uint32) {
	time.AfterFunc(delay, func() { w32(procPostThreadMessageW, uintptr(a.thread), wmChange, uintptr(state), 0) })
}

// change shows a hidden main window again and paints state.
func (a *w32App) change(state uint32) error {
	if a.hidden {
		a.hidden = false
		w32(procShowWindow, uintptr(a.main), showNormal)
	}
	a.state = state
	// Read before the write: kago can read the file before this thread
	// returns from writing it.
	idle := time.Now()
	if err := a.signal("idle"); err != nil {
		return err
	}
	if err := timeline("idle", idle); err != nil {
		return err
	}
	redraw(a.main)
	return timeline("drawn", time.Now())
}

// clientOrigin is the screen position of the main window's client area.
func (a *w32App) clientOrigin() winPoint {
	var p winPoint
	// #nosec G103 -- ClientToScreen updates the POINT it is given.
	w32(procClientToScreen, uintptr(a.main), uintptr(unsafe.Pointer(&p)))
	return p
}
