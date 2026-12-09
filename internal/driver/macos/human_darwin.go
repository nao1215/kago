//go:build darwin

package macos

import (
	"context"

	"github.com/nao1215/kago/internal/diag"
)

// hidCounts are the event counters of the HID system: what keyboards,
// mice and people sent. kago posts its own events after the HID system, so
// they never count.
type hidCounts struct {
	// Total counts every input event.
	Total uint64 `json:"total"`
	// Keys counts key presses.
	Keys uint64 `json:"keys"`
	// Moves counts pointer moves and drags.
	Moves uint64 `json:"moves"`
	// Buttons counts button presses.
	Buttons uint64 `json:"buttons"`
	// Wheel counts wheel events.
	Wheel uint64 `json:"wheel"`
}

// readHID returns the HID system's counters.
func (s *session) readHID(ctx context.Context) (hidCounts, error) {
	var c hidCounts
	err := s.bridge.call(ctx, "human", nil, &c)
	return c, err
}

// humanInput returns the KGO4006 error once the HID system counted an
// event since the session started, and keeps returning it. An error
// reading the counters is returned as it is.
func (s *session) humanInput(ctx context.Context) error {
	if err := s.human.Load(); err != nil {
		return *err
	}
	now, err := s.readHID(ctx)
	if err != nil || now.Total == s.hidBaseline.Total {
		return err
	}
	human := diag.HumanInput.Errorf("the keyboard or mouse sent %d events kago did not send: %d key presses, %d button presses, %d pointer moves, %d wheel events",
		now.Total-s.hidBaseline.Total, now.Keys-s.hidBaseline.Keys, now.Buttons-s.hidBaseline.Buttons, now.Moves-s.hidBaseline.Moves, now.Wheel-s.hidBaseline.Wheel)
	s.human.CompareAndSwap(nil, &human)
	return *s.human.Load()
}
