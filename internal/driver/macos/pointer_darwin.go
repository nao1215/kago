//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"image"
	"time"

	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/gui"
)

// dragGap is how long a drag rests after the application answered that it
// read a part, before it sends the next. The answers travel between kago and
// the application directly, while the input passes through the window
// server, which can still hold the move when the application answers: then
// macOS joined it with the next (1 move in 25 drags on a CI runner). A drag
// by hand spends longer than this between two moves.
const dragGap = 10 * time.Millisecond

// dragRead waits until the application read the last part of a drag, then
// rests dragGap.
func (s *session) dragRead(ctx context.Context) error {
	if err := s.fence(ctx); err != nil {
		return err
	}
	return kit.Pause(ctx, dragGap)
}

// clickGap is the time, in milliseconds, between the application's reading
// of one click of a multi-click and the press of the next: well inside the
// double-click interval (500 ms by default).
const clickGap = kit.ClickGap

// clickReadLimit bounds the wait for the application to read one click of
// a multi-click. The application tells a double-click from two clicks by
// the time between the presses, so the next press must follow within the
// double-click interval even while the application is busy: a double-click
// on Qt Designer's New Form dialog took 880 ms on a CI runner and reached
// it as two single clicks (1 in 50 runs; none in 80 with this limit). The
// press then waits in the queue until the application reads it.
const clickReadLimit = 200 * time.Millisecond

// awaitClickRead waits until the application read the click before, or
// clickReadLimit at most.
func awaitClickRead(ctx context.Context, fence func(context.Context) error) error {
	limited, cancel := context.WithTimeout(ctx, clickReadLimit)
	defer cancel()
	err := fence(limited)
	if err != nil && ctx.Err() == nil && limited.Err() != nil {
		return nil
	}
	return err
}

// pointer moves to the first point in the client area of w and clicks,
// drags or scrolls there, every event carrying flags.
func (s *session) pointer(ctx context.Context, w appWindow, in gui.Input, flags uint64) error {
	p := in.Points
	if len(p) < 2 {
		return fmt.Errorf("pointer action needs coordinates")
	}
	if s.sel.selected != 0 && !image.Pt(p[0], p[1]).In(image.Rectangle{Max: w.client.Size()}) {
		return fmt.Errorf("pointer (%d, %d) is outside the selected window's client area %dx%d", p[0], p[1], w.client.Dx(), w.client.Dy())
	}
	at := func(x, y int) image.Point { return w.client.Min.Add(image.Pt(x, y)) }
	start := at(p[0], p[1])
	if err := s.moveTo(ctx, start, "", flags); err != nil {
		return err
	}
	switch in.Kind {
	case gui.Move:
		return nil
	case gui.Drag:
		if len(p) != 4 {
			return fmt.Errorf("drag needs four coordinates")
		}
		return s.drag(ctx, start, kit.DragPath(p), at, flags)
	case gui.Wheel:
		if len(p) != 3 {
			return fmt.Errorf("wheel needs three values")
		}
		return s.scroll(ctx, start, wheelEvents(p[2], flags))
	case gui.Click:
		return s.click(ctx, clickEvents(start, in.Button, in.Count, flags))
	default:
		return fmt.Errorf("unknown input %q", in.Kind)
	}
}

// drag presses the left button at start, moves through path, whose points
// at turns into screen points, and releases it at the end.
func (s *session) drag(ctx context.Context, start image.Point, path []image.Point, at func(x, y int) image.Point, flags uint64) error {
	left := string(gui.Left)
	if err := s.post([]event{{Kind: "down", X: start.X, Y: start.Y, Button: left, Clicks: 1, Flags: flags}}); err != nil {
		return err
	}
	release := func(end image.Point) error {
		return s.post([]event{{Kind: "up", X: end.X, Y: end.Y, Button: left, Clicks: 1, Flags: flags}})
	}
	// Each part waits until the application read the one before, as a
	// hand's drag does: the motion after the press, every move after
	// the last, the release after the motion. macOS joins the moves an
	// application has not read yet into one at the last point, so a
	// drag sent in one go reached an application still busy with the
	// press as a single move to its end. rosier, whose filmstrip covers
	// that end, then saw the press and no motion at all.
	if err := s.dragRead(ctx); err != nil {
		return errors.Join(err, release(start))
	}
	end := start
	for _, q := range path {
		end = at(q.X, q.Y)
		err := s.moveTo(ctx, end, left, flags)
		if err == nil {
			err = s.dragRead(ctx)
		}
		if err != nil {
			return errors.Join(err, release(end))
		}
	}
	return release(end)
}

// click posts the clicks of a click action. Each further click waits until
// the application read the one before, clickReadLimit at most, then rests
// clickGap. The window server stamps an event when it delivers it, so a
// pause between posts alone could reach the application as a smaller gap:
// presses posted 30 ms apart arrived 17 ms apart on a CI runner
// (TestHeadlessDoubleClickGap).
func (s *session) click(ctx context.Context, clicks [][]event) error {
	for i, click := range clicks {
		if i > 0 {
			if err := awaitClickRead(ctx, s.fence); err != nil {
				return err
			}
			if err := kit.Pause(ctx, clickGap*time.Millisecond); err != nil {
				return err
			}
		}
		if err := s.post(click); err != nil {
			return err
		}
	}
	return nil
}

// clickEvents returns the press and the release of each of count clicks
// of b at the point, each press numbered as the click count the application
// reads.
func clickEvents(at image.Point, b gui.Button, count int, flags uint64) [][]event {
	if b == "" {
		b = gui.Left
	}
	clicks := make([][]event, 0, max(count, 1))
	for i := 1; i <= max(count, 1); i++ {
		clicks = append(clicks, []event{
			{Kind: "down", X: at.X, Y: at.Y, Button: string(b), Clicks: i, Flags: flags},
			{Kind: "up", X: at.X, Y: at.Y, Button: string(b), Clicks: i, Flags: flags},
		})
	}
	return clicks
}

// scroll posts wheel notches one at a time at the point. macOS joins a
// scroll event the application has not read yet with the next one, and an
// application that counts events, such as one that zooms a step per event,
// would see fewer notches than the spec sent. Waiting for the application
// to answer an accessibility request between notches is not enough: the
// answer does not pass through the event queue, so the first notch can
// still be queued (CI saw 2 joined notches in 40 runs). A pointer move to
// the point between two notches keeps them apart in the queue; the pointer
// is already there, so the application sees no motion.
func (s *session) scroll(ctx context.Context, at image.Point, notches []event) error {
	for i, notch := range notches {
		if i > 0 {
			if err := s.fence(ctx); err != nil {
				return err
			}
			if err := s.post([]event{{Kind: "move", X: at.X, Y: at.Y, Flags: notch.Flags}}); err != nil {
				return err
			}
		}
		if err := s.post([]event{notch}); err != nil {
			return err
		}
	}
	return nil
}

// wheelEvents scrolls notches, one line each: negative ones up, away from
// the user, as in the spec, which Quartz takes as a positive delta.
func wheelEvents(notches int, flags uint64) []event {
	line := -1
	if notches < 0 {
		line = 1
	}
	events := make([]event, 0, max(notches, -notches))
	for range max(notches, -notches) {
		events = append(events, event{Kind: "wheel", Lines: line, Flags: flags})
	}
	return events
}

// moveTo moves the pointer to the screen point, as a drag of button when it
// is set, and waits until the system reports it there.
func (s *session) moveTo(ctx context.Context, to image.Point, button string, flags uint64) error {
	if err := s.post([]event{{Kind: "move", X: to.X, Y: to.Y, Button: button, Flags: flags}}); err != nil {
		return err
	}
	var at point
	return poll(ctx, func() (bool, error) {
		at = cursor()
		return at.X == to.X && at.Y == to.Y, nil
	}, func(err error) error {
		return fmt.Errorf("pointer did not reach (%d, %d), remained at (%d, %d): %w", to.X, to.Y, at.X, at.Y, err)
	})
}
