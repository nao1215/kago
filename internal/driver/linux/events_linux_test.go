//go:build linux

package linux

import (
	"testing"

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
		s.pong(pingReply(s, 99, 100+token))
	}
	s.pong(pingReply(s, 11, token))
	s.pong(pingReply(s, 10, stale))
	select {
	case <-answered:
		t.Fatal("an unrelated reply completed the ping")
	default:
	}
	s.pong(pingReply(s, 10, token))
	select {
	case <-answered:
	default:
		t.Fatal("the reply to the ping was dropped")
	}
}
