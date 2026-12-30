//go:build windows

package windows

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/process"
	win "golang.org/x/sys/windows"
)

// TestSenderTracksHeldInput checks that the sender remembers keys and
// buttons pressed and not released, so every exit path can release them.
func TestSenderTracksHeldInput(t *testing.T) {
	var s sender
	shift := namedKeys["shift"]
	for _, e := range []input{press(shift), button(mouseRightDown, 0), press(namedKeys["f1"]), release(namedKeys["f1"]), keyEvent(0, 'x', keyUnicode)} {
		s.track(e)
	}
	if len(s.held) != 2 || s.held[0].code != uint32(shift.code) || !s.held[1].mouse || s.held[1].code != mouseRightDown {
		t.Fatalf("held %+v", s.held)
	}
	s.track(button(mouseRightUp, 0))
	s.track(release(shift))
	if len(s.held) != 0 {
		t.Fatalf("released input still held: %+v", s.held)
	}
}

// TestSenderGivesUpAStuckCall proves that a call the input thread cannot
// finish ends at its caller's deadline, that later calls do too, that the
// thread works again once the call returned, and that a call after stop, as
// human input can make while a session closes, fails instead of panicking.
func TestSenderGivesUpAStuckCall(t *testing.T) {
	s, err := startSender(false)
	if err != nil {
		t.Fatal(err)
	}
	free := make(chan struct{})
	expired, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.do(expired, func() error { <-free; return nil }); !errors.Is(err, kit.ErrNoAnswer) {
		t.Errorf("a stuck call: %v", err)
	}
	start := time.Now()
	if err := s.do(expired, func() error { return nil }); !errors.Is(err, kit.ErrNoAnswer) {
		t.Errorf("a call behind it: %v", err)
	}
	if took := time.Since(start); took > answerGrace/2 {
		t.Errorf("a call behind it got its own grace: %s", took)
	}
	close(free)
	want := errors.New("result")
	if err := s.do(t.Context(), func() error { return want }); !errors.Is(err, want) {
		t.Errorf("a call after it returned: %v", err)
	}
	s.stop()
	if err := s.do(t.Context(), func() error { return nil }); err == nil {
		t.Error("a call after stop succeeded")
	}
}

// TestRaiseGivesUpAHungWindow raises a window whose thread sleeps for a
// minute, as an application that hangs while kago brings it to the front.
func TestRaiseGivesUpAHungWindow(t *testing.T) {
	const title = "kago hung window"
	// The window takes its title immediately before its thread sleeps.
	script := `Add-Type -AssemblyName System.Windows.Forms; $f = New-Object Windows.Forms.Form; $f.Add_Shown({ $f.Text = '` + title + `'; [Threading.Thread]::Sleep(60000) }); [void]$f.ShowDialog()`
	owner, err := newJob()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := owner.close(); err != nil {
			t.Error(err)
		}
	}()
	app, err := process.Start(t.Context(), "powershell", []string{"-NoProfile", "-Command", script}, os.Environ(), "", process.NewLog(), owner.owned())
	if err != nil {
		t.Fatal(err)
	}
	stop := func() {
		if _, _, err := app.Stop(); err != nil {
			t.Error(err)
		}
	}
	defer stop()
	name, err := win.UTF16PtrFromString(title)
	if err != nil {
		t.Fatal(err)
	}
	find := win.NewLazySystemDLL("user32.dll").NewProc("FindWindowW")
	var h win.HWND
	waiting, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	err = poll(waiting, func() (bool, error) {
		// #nosec G103 -- FindWindowW reads the title it is given.
		h = win.HWND(value(find, 0, uintptr(unsafe.Pointer(name))))
		return h != 0, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	in, err := startSender(false)
	if err != nil {
		t.Fatal(err)
	}
	s := &session{input: in}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	start := time.Now()
	// The first attempt can come back at once, while Windows does not count
	// the window as hung yet.
	var refused, raised error
	for ctx.Err() == nil && raised == nil {
		refused, raised = s.raise(ctx, h, false)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("the raise took %s", took)
	}
	t.Logf("gave up after %s: %v (attachment refused: %v)", time.Since(start), raised, refused)
	stop()
	start = time.Now()
	in.stop()
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("the input thread took %s to end after the application did", took)
	}
}
