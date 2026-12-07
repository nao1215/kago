//go:build linux

package linux

import (
	"context"
	"strings"
	"testing"
	"time"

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
	return xproto.ClientMessageEvent{Format: 32, Window: s.root, Type: s.wmProtocols, Data: xproto.ClientMessageDataUnionData32New([]uint32{uint32(s.netWmPing), token, uint32(window), 0, 0})}
}

// TestPongReachesItsPing proves unrelated _NET_WM_PING replies, such as
// another client's probes, a reply naming another window, or the reply to an
// earlier ping, neither displace nor complete kago's ping.
func TestPongReachesItsPing(t *testing.T) {
	s := &session{root: 1, wmProtocols: 2, netWmPing: 3}
	stale, _, forgetStale := s.replies.expect(10)
	forgetStale()
	token, answered, forget := s.replies.expect(10)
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
	s := &session{conn: d.conn, root: 1, changes: make(chan struct{}, 1), eventsDone: make(chan struct{})}
	go s.events()
	d.send(t, xproto.CreateNotifyEvent{Parent: 1, Window: 5, BorderWidth: 1}.Bytes())
	d.send(t, xproto.ConfigureNotifyEvent{Event: 1, Window: 5}.Bytes())
	<-s.changes
	time.AfterFunc(50*time.Millisecond, func() { close(release) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.repairs.settled(ctx); err == nil || !strings.Contains(err.Error(), "repaint window 5") {
		t.Fatalf("capture did not wait for the repair: %v", err)
	}
}
