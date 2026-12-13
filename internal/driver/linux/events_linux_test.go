//go:build linux

package linux

import (
	"context"
	"errors"
	"image"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/shape"
	"github.com/jezek/xgb/xproto"
)

func TestBorderChanged(t *testing.T) {
	borders := map[xproto.Window]uint16{}
	if borderChanged(borders, 7, 1) {
		t.Fatal("first configure of an unknown window reported a change")
	}
	if borderChanged(borders, 7, 1) {
		t.Fatal("unchanged border reported a change")
	}
	if !borderChanged(borders, 7, 0) {
		t.Fatal("removed border not reported")
	}
	if borderChanged(borders, 7, 0) {
		t.Fatal("removal reported twice")
	}
	borders[8] = 1
	if !borderChanged(borders, 8, 0) {
		t.Fatal("border recorded at creation not compared")
	}
}

// pingReply returns the _NET_WM_PING answer a client sends for token and window.
func pingReply(s *session, window xproto.Window, token uint32) xproto.ClientMessageEvent {
	return xproto.ClientMessageEvent{Format: 32, Window: s.root, Type: s.atoms.wmProtocols, Data: xproto.ClientMessageDataUnionData32New([]uint32{uint32(s.atoms.netWmPing), token, uint32(window), 0, 0})}
}

// TestPongReachesItsPing proves unrelated _NET_WM_PING replies, such as
// another client's probes, a reply naming another window, or the reply to an
// earlier ping, neither displace nor complete kago's ping.
func TestPongReachesItsPing(t *testing.T) {
	s := &session{root: 1, atoms: atomTable{wmProtocols: 2, netWmPing: 3}}
	stale, _, forgetStale := s.loop.replies.expect(10)
	forgetStale()
	token, answered, forget := s.loop.replies.expect(10)
	defer forget()
	for token := range uint32(8) {
		s.answer(pingReply(s, 99, 100+token))
	}
	s.answer(pingReply(s, 11, token))
	s.answer(pingReply(s, 10, stale))
	select {
	case <-answered:
		t.Fatal("an unrelated reply completed the ping")
	default:
	}
	s.answer(pingReply(s, 10, token))
	select {
	case <-answered:
	default:
		t.Fatal("the reply to the ping was dropped")
	}
}

// TestBorderRepairPrecedesCapture proves a border repair whose change
// notification was published finishes before capture reads its outcome: the
// repair's failure is reported, although its first request is answered only
// after the notification.
func TestBorderRepairPrecedesCapture(t *testing.T) {
	release := make(chan struct{})
	d := newFakeDisplay(t, func(r fakeRequest) []byte {
		if r.major == 61 { // ClearArea fails once the test lets it.
			<-release
			return fakeError(11, r)
		}
		return nil
	})
	s := &session{conn: d.conn, root: 1, loop: eventLoop{changes: make(chan struct{}, 1), done: make(chan struct{})}}
	go s.events()
	d.send(t, xproto.CreateNotifyEvent{Parent: 1, Window: 5, BorderWidth: 1}.Bytes())
	d.send(t, xproto.ConfigureNotifyEvent{Event: 1, Window: 5}.Bytes())
	<-s.loop.changes
	time.AfterFunc(50*time.Millisecond, func() { close(release) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.loop.repairs.settled(ctx); err == nil || !strings.Contains(err.Error(), "repaint window 5") {
		t.Fatalf("capture did not wait for the repair: %v", err)
	}
}

// TestShapeChangeIsAChange proves a SHAPE notification alone publishes a
// change, so settling sees a popup that only changes its shape.
func TestShapeChangeIsAChange(t *testing.T) {
	const firstEvent = 64
	d := newFakeDisplay(t, func(r fakeRequest) []byte {
		if r.major != 98 || string(r.body[4:4+xgb.Get16(r.body)]) != "SHAPE" { // QueryExtension
			return nil
		}
		reply := fakeReply(nil)
		reply[8], reply[9], reply[10] = 1, fakeExtensions["SHAPE"], firstEvent
		return reply
	})
	displays.Lock()
	err := registerExtension(d.conn, "SHAPE", shape.Init)
	displays.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	s := &session{conn: d.conn, root: 1, loop: eventLoop{changes: make(chan struct{}, 1), done: make(chan struct{})}}
	go s.events()
	event := shape.NotifyEvent{AffectedWindow: 5, Shaped: true}.Bytes()
	event[0] = firstEvent
	d.send(t, event)
	select {
	case <-s.loop.changes:
	case <-time.After(10 * time.Second):
		t.Fatal("a shape change published no change")
	}
}

// blockedIn waits until a goroutine is blocked in a select inside function,
// so a test can change what that goroutine waits for after it started waiting.
func blockedIn(t *testing.T, function string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		buf := make([]byte, 1<<20)
		for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			if strings.Contains(g, "[select") && strings.Contains(g, function) {
				return
			}
		}
		runtime.Gosched()
	}
	t.Fatalf("no goroutine blocked in %s", function)
}

// TestRepairsSettledWaitsForEveryGeneration proves a capture waiting for
// repair A goes on waiting when repair B is registered after A finished but
// before the waiter woke.
func TestRepairsSettledWaitsForEveryGeneration(t *testing.T) {
	var r repairs
	r.add(5)
	settled := make(chan error, 1)
	go func() { settled <- r.settled(context.Background()) }()
	blockedIn(t, "(*repairs).settled")
	// A finishes and B is registered before the waiter can run again.
	r.mu.Lock()
	close(r.idle)
	r.queue, r.idle = []xproto.Window{6}, make(chan struct{})
	r.mu.Unlock()
	select {
	case err := <-settled:
		t.Fatalf("settled returned with repair B pending: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	r.finish(6, errors.New("lost"))
	if err := <-settled; err == nil || !strings.Contains(err.Error(), "repaint window 6") {
		t.Fatalf("settled did not report repair B: %v", err)
	}
}

// TestCaptureReadsAfterTheRepairs proves the frame read of a capture follows
// every pending border repair: the read sees the repair finished and the
// repair's failure fails the capture.
func TestCaptureReadsAfterTheRepairs(t *testing.T) {
	var s session
	s.loop.repairs.add(5)
	time.AfterFunc(50*time.Millisecond, func() { s.loop.repairs.finish(5, errors.New("lost")) })
	read := false
	_, err := s.readRepaired(context.Background(), func() (*image.RGBA, error) {
		read = true
		return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
	})
	if err == nil || !strings.Contains(err.Error(), "repaint window 5") || read {
		t.Fatalf("capture read the frame before the repair finished: %v, read %t", err, read)
	}
	frame, err := s.readRepaired(context.Background(), func() (*image.RGBA, error) {
		read = true
		return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
	})
	if err != nil || frame == nil || !read {
		t.Fatalf("capture with no repair pending: %v", err)
	}
}

// TestMappedSince returns the windows mapped after a mark, oldest first, and
// only the last mappedKept of them once more were mapped.
func TestMappedSince(t *testing.T) {
	t.Parallel()
	var m mapped
	m.add(1)
	mark := m.mark()
	if got := m.since(mark); len(got) != 0 {
		t.Fatalf("since(mark) right after the mark = %v, want none", got)
	}
	m.add(2)
	m.add(3)
	if got := m.since(mark); !slices.Equal(got, []xproto.Window{2, 3}) {
		t.Fatalf("since(mark) = %v, want [2 3]", got)
	}
	for i := range mappedKept + 5 {
		m.add(xproto.Window(100 + i))
	}
	got := m.since(mark)
	if len(got) != mappedKept || got[len(got)-1] != xproto.Window(100+mappedKept+4) {
		t.Fatalf("since(mark) after overflow kept %d windows ending at %v, want the last %d", len(got), got[len(got)-1], mappedKept)
	}
}
