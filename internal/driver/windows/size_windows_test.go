//go:build windows

package windows

import (
	"context"
	"errors"
	"image"
	"runtime"
	"testing"
	"time"
	"unsafe"

	win "golang.org/x/sys/windows"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// TestFitWaitsForItsPlacement sizes windows whose thread starts reading
// messages after a delay and then reads one every 40 ms, so the placement
// fit posts lands several polls after it was requested. fit must not take
// the default position, which the window keeps meanwhile, for a frame to
// correct: such corrections land after the placement, once fit returned,
// and moved the client area off the screen. The delays vary where fit's
// polls fall in the window's 40 ms.
func TestFitWaitsForItsPlacement(t *testing.T) {
	const width, height = 320, 240
	want := image.Rectangle{Min: clientOrigin, Max: clientOrigin.Add(image.Pt(width, height))}
	for delay := time.Duration(0); delay <= 60*time.Millisecond; delay += 5 * time.Millisecond {
		h := slowWindow(t, delay)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		s := &session{sel: selection{size: [2]int{width, height}}}
		got, err := s.fit(ctx, h)
		if err != nil || got != want {
			cancel()
			t.Fatalf("delay %s: fit returned %v, %v; want %v", delay, got, err, want)
		}
		// Five more messages: any placement still queued lands meanwhile.
		watch, stop := context.WithTimeout(ctx, 200*time.Millisecond)
		var moved []image.Rectangle
		err = poll(watch, func() (bool, error) {
			got, err := clientRect(h)
			if got != want && (len(moved) == 0 || moved[len(moved)-1] != got) {
				moved = append(moved, got)
			}
			return false, err
		}, func(error) error { return nil })
		stop()
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if len(moved) > 0 {
			t.Fatalf("delay %s: the client area left %v after fit returned: %v", delay, want, moved)
		}
	}
}

// TestFitReportsLogicalSizes names app.size, not the device pixels it
// asked for, when the window does not take the size: the engine turns
// Requested into "raise app.size to at least", which at 125% read 400x300
// for an app.size of 320x240.
func TestFitReportsLogicalSizes(t *testing.T) {
	// The window reads no message before fit gives up.
	h := slowWindow(t, 5*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	s := &session{sel: selection{size: [2]int{320, 240}}, scale: 125}
	_, err := s.fit(ctx, h)
	var size *gui.SizeError
	if !errors.As(err, &size) {
		t.Fatalf("fit = %v, want a SizeError", err)
	}
	if size.Requested != [2]int{320, 240} {
		t.Errorf("Requested = %v, want app.size [320 240]", size.Requested)
	}
	client, err := clientRect(h)
	if err != nil {
		t.Fatal(err)
	}
	if want := [2]int{s.scale.Logical(client.Dx()), s.scale.Logical(client.Dy())}; size.Observed != want {
		t.Errorf("Observed = %v, want the %v device client area in logical pixels, %v", size.Observed, client.Size(), want)
	}
}

// TestPlacementStep replays what fit read on CI when the test client's
// thread applied the placement late: the window stayed at its default
// position, frame (130,130), for two reads. The step must repeat the
// request instead of shifting the frame by (-98,-121), which put the client
// area at (-58,-81) once both requests landed. A window that draws its own
// frame, without a title bar or borders, gets its frame shifted once the
// request landed.
func TestPlacementStep(t *testing.T) {
	want := image.Rect(40, 40, 360, 280)
	outer := image.Rect(32, 9, 368, 288)
	defaultFrame, defaultClient := image.Rect(130, 130, 466, 409), image.Rect(138, 161, 458, 401)
	// A frameless window's client area is the frame, so the frame moves to want.
	shifted := want
	type read struct {
		client, window image.Rectangle
		done           bool
		next           *image.Rectangle
	}
	for name, reads := range map[string][]read{
		"late": {
			{client: defaultClient, window: defaultFrame},
			{client: defaultClient, window: defaultFrame, next: &outer},
			{client: defaultClient, window: defaultFrame, next: &outer},
			{client: want, window: outer, done: true},
		},
		"frameless": {
			{client: outer, window: outer},
			{client: outer, window: outer, next: &shifted},
			{client: outer, window: outer, next: &shifted},
			{client: want, window: shifted, done: true},
		},
	} {
		p := placement{want: want, outer: outer}
		for i, r := range reads {
			p.client, p.window = r.client, r.window
			done, next := p.step()
			if done != r.done || (next == nil) != (r.next == nil) || (next != nil && *next != *r.next) {
				t.Fatalf("%s read %d: done %t, next %v; want %t, %v", name, i, done, next, r.done, r.next)
			}
		}
	}
}

// TestPlacementStepRounded replays the reads of windows reporting 96 DPI on
// the 125% runner (crossplatform run 48936902287): the frame landed off the
// request and the client area off want. The step takes the landed frame for
// the request and corrects the client area from it; the same frame at 100%
// is still a request on its way.
func TestPlacementStepRounded(t *testing.T) {
	want := image.Rect(40, 40, 840, 640)
	outer := image.Rect(32, 9, 848, 648)
	// wx_controls.py kept the frame's size; its client area shrank.
	landed := image.Rect(33, 9, 849, 648)
	client := image.Rect(43, 48, 839, 638)
	corrected := image.Rect(30, 1, 850, 650)
	tk := image.Rect(30, 1, 850, 650)
	type read struct {
		client, window image.Rectangle
		done           bool
		next           *image.Rectangle
	}
	for name, c := range map[string]struct {
		scale driver.Scale
		reads []read
	}{
		"125% wx": {125, []read{
			{client: client, window: landed},
			{client: client, window: landed, next: &corrected},
			{client: want, window: corrected, done: true},
		}},
		"100%": {100, []read{
			{client: client, window: landed},
			{client: client, window: landed, next: &outer},
		}},
		// Tk kept its client size; its frame grew right and down.
		"125% Tk": {125, []read{
			{client: image.Rect(43, 48, 843, 648), window: image.Rect(33, 9, 853, 658)},
			{client: image.Rect(43, 48, 843, 648), window: image.Rect(33, 9, 853, 658), next: &tk},
			{client: want, window: tk, done: true},
		}},
		// The default position is far from the request: wait for it.
		"125% late": {125, []read{
			{client: image.Rect(138, 161, 938, 761), window: image.Rect(130, 130, 946, 769)},
			{client: image.Rect(138, 161, 938, 761), window: image.Rect(130, 130, 946, 769), next: &outer},
		}},
	} {
		p := placement{want: want, outer: outer, slack: slack(c.scale, want, outer)}
		reads := c.reads
		for i, r := range reads {
			p.client, p.window = r.client, r.window
			done, next := p.step()
			if done != r.done || (next == nil) != (r.next == nil) || (next != nil && *next != *r.next) {
				t.Fatalf("%s read %d: done %t, next %v; want %t, %v", name, i, done, next, r.done, r.next)
			}
		}
	}
}

// slowWindow opens an overlapped window at the default position on a
// thread that waits delay and then reads one message every 40 ms until the
// test ends.
func slowWindow(t *testing.T, delay time.Duration) win.HWND {
	t.Helper()
	user := win.NewLazySystemDLL("user32.dll")
	register, create, show := user.NewProc("RegisterClassExW"), user.NewProc("CreateWindowExW"), user.NewProc("ShowWindow")
	defaultProc, destroy, dispatch := user.NewProc("DefWindowProcW"), user.NewProc("DestroyWindow"), user.NewProc("DispatchMessageW")
	// WS_OVERLAPPEDWINDOW, CW_USEDEFAULT, SW_SHOWNOACTIVATE and PM_REMOVE.
	const overlapped, useDefault, showNoActivate, peekRemove = 0x00CF0000, 0x80000000, 4, 1
	name, err := win.UTF16PtrFromString("kago-fit-test")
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
	}{proc: defaultProc.Addr(), name: name}
	class.size = uint32(unsafe.Sizeof(class))
	// #nosec G103 -- RegisterClassExW reads the class it is given.
	value(register, uintptr(unsafe.Pointer(&class)))
	windows := make(chan win.HWND, 1)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer close(stopped)
		// #nosec G103 -- CreateWindowExW reads the class name and title.
		h := value(create, 0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), overlapped, useDefault, useDefault, 400, 300, 0, 0, 0, 0)
		if h != 0 {
			value(show, h, showNoActivate)
		}
		windows <- win.HWND(h)
		if h == 0 {
			return
		}
		var msg message
		for wait := delay; ; wait = 40 * time.Millisecond {
			select {
			case <-stop:
				value(destroy, h)
				return
			case <-time.After(wait):
			}
			// #nosec G103 -- PeekMessageW writes the MSG it is given; DispatchMessageW reads it.
			if value(procPeekMessageW, uintptr(unsafe.Pointer(&msg)), 0, 0, 0, peekRemove) != 0 {
				value(dispatch, uintptr(unsafe.Pointer(&msg)))
			}
		}
	}()
	h := <-windows
	if h == 0 {
		t.Fatal("CreateWindowExW failed")
	}
	t.Cleanup(func() {
		close(stop)
		<-stopped
	})
	return h
}

// A custom frame can consume a different inset after relayout. Correct
// both edges only once the new outer frame has landed and held.
func TestResizeCustomFrameAt125(t *testing.T) {
	s := &session{scale: 125, sel: selection{size: [2]int{420, 300}}}
	want := s.clientArea()
	if want.Size() != image.Pt(525, 375) {
		t.Fatal(want)
	}
	p := placement{want: want, outer: want.Inset(-10)}
	p.window, p.client = p.outer, p.outer.Inset(4)
	if done, next := p.step(); done || next != nil {
		t.Fatal("corrected an unsettled frame")
	}
	if done, next := p.step(); done || next == nil || *next != want.Inset(-4) {
		t.Fatalf("adjusted frame: %v", next)
	}
	p.window, p.client = p.outer, want
	if done, next := p.step(); !done || next != nil {
		t.Fatal("adjusted frame did not settle")
	}
}
