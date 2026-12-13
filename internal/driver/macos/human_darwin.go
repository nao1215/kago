//go:build darwin

package macos

import (
	"sync/atomic"
	"time"

	"github.com/nao1215/kago/internal/diag"
)

// inputSource tells the input kago posts from the input people send.
type inputSource struct {
	// hidBaseline holds the HID system's counters when the session
	// started; human holds the KGO4006 error once they moved.
	hidBaseline hidCounts
	human       atomic.Pointer[error]
	// posted is when the last Input began posting events, zero before.
	posted time.Time
}

// hidCounts are the event counters of the HID system: what keyboards,
// mice and people sent. kago posts its own events after the HID system, so
// they never count.
type hidCounts struct {
	// Keys counts key presses.
	Keys uint64
	// Moves counts pointer moves and drags.
	Moves uint64
	// Buttons counts button presses.
	Buttons uint64
	// Wheel counts wheel events.
	Wheel uint64
}

// humanInput returns the KGO4006 error once the HID system counted an
// event since the session started, and keeps returning it.
func (s *session) humanInput() error {
	if err := s.input.human.Load(); err != nil {
		return *err
	}
	now := readHID()
	if now == s.input.hidBaseline {
		return nil
	}
	human := diag.HumanInput.Errorf("the keyboard or mouse sent input kago did not send: %d key presses, %d button presses, %d pointer moves, %d wheel events",
		now.Keys-s.input.hidBaseline.Keys, now.Buttons-s.input.hidBaseline.Buttons, now.Moves-s.input.hidBaseline.Moves, now.Wheel-s.input.hidBaseline.Wheel)
	s.input.human.CompareAndSwap(nil, &human)
	return *s.input.human.Load()
}
