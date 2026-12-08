//go:build windows

package windows

import "testing"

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
