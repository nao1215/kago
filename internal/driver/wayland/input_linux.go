//go:build linux

package wayland

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"time"

	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
	"github.com/nao1215/kago/internal/gui"
)

// clickGapMS is the event-time gap between the presses of a multi-click.
// Wayland events carry the times kago writes, so the gap does not depend
// on how fast kago sends them.
const clickGapMS = kit.ClickGap

// lastInput records what the last input left for the next input and for
// AwaitInputRead.
type lastInput struct {
	// pointerOver is the container the last pointer action moved the
	// pointer into; 0 before the first.
	pointerOver int64
	// queuedBefore holds the bytes queued on the application's connections
	// when the last input began, by socket inode.
	queuedBefore map[uint32]uint32
	// mark is the application's CPU time at the end of the last
	// AwaitInputRead, until the next input measures background from it:
	// the share of one CPU the application used meanwhile.
	mark       *cpuMark
	background float64
}

// Input delivers one action to the selected window.
func (s *session) Input(ctx context.Context, in gui.Input) error {
	return s.bounded(ctx, func(ctx context.Context) error { return s.input(ctx, in) })
}

func (s *session) input(ctx context.Context, in gui.Input) (err error) {
	client, err := s.target(ctx)
	if err != nil {
		return err
	}
	if s.lastInput.queuedBefore, err = s.inputQueues(ctx); err != nil {
		return err
	}
	s.markBackground()
	// sway sends a modifier state only to the window with the keyboard
	// focus, and a click focuses its window only after kago pressed the
	// modifiers, a scroll never. A pointer action with modifiers focuses its
	// window first, so the window sees them as under X11.
	if in.Kind == gui.Key || in.Kind == gui.Type || len(in.Modifiers) > 0 {
		if err := s.ipc.command(ctx, fmt.Sprintf("[con_id=%d] focus", s.windows.addressed())); err != nil {
			return err
		}
	}
	var held []key
	defer func() { err = errors.Join(err, s.releaseKeys(held)) }()
	for _, mod := range in.Modifiers {
		k, err := s.dev.key(ctx, string(mod), statePressed, s.awaitRead)
		if err != nil {
			return err
		}
		held = append(held, k)
	}
	switch in.Kind {
	case gui.Key:
		keys, err := gui.ParseChord(in.Text, runtime.GOOS)
		if err != nil {
			return err
		}
		return s.press(ctx, keys)
	case gui.Type:
		for _, r := range in.Text {
			if err := s.press(ctx, []string{string(r)}); err != nil {
				return err
			}
		}
		return nil
	default:
		return s.pointer(ctx, client, in)
	}
}

// press holds keys down in order, adding shift for a shifted character,
// and releases them in reverse.
func (s *session) press(ctx context.Context, names []string) (err error) {
	var pressed []key
	defer func() { err = errors.Join(err, s.releaseKeys(pressed)) }()
	for _, name := range names {
		if shifted(name) {
			shift, err := s.dev.key(ctx, "shift", statePressed, s.awaitRead)
			if err != nil {
				return err
			}
			pressed = append(pressed, shift)
		}
		k, err := s.dev.key(ctx, name, statePressed, s.awaitRead)
		if err != nil {
			return err
		}
		pressed = append(pressed, k)
	}
	return nil
}

func (s *session) releaseKeys(keys []key) error {
	var failures []error
	for i := len(keys) - 1; i >= 0; i-- {
		failures = append(failures, s.dev.sendKey(keys[i].code, stateReleased))
	}
	return errors.Join(failures...)
}

func (s *session) pointer(ctx context.Context, client rect, in gui.Input) error {
	p := in.Points
	if len(p) < 2 {
		return errors.New("pointer action needs coordinates")
	}
	moveTo := func(x, y int) error {
		if x < 0 || y < 0 || x >= client.Width || y >= client.Height {
			return fmt.Errorf("pointer (%d, %d) is outside the selected window %dx%d", x, y, client.Width, client.Height)
		}
		return s.dev.moveTo(client.X+x, client.Y+y, s.Width, s.Height)
	}
	if err := s.enter(client, p[0], p[1], moveTo); err != nil {
		return err
	}
	if err := moveTo(p[0], p[1]); err != nil {
		return err
	}
	switch in.Kind {
	case gui.Move:
		return nil
	case gui.Drag:
		if len(p) != 4 {
			return errors.New("drag needs four coordinates")
		}
		// Each event of the drag reaches the application in a read of its
		// own, as a mouse moved by hand sends them: a toolkit such as iced
		// handles the events of one read at the pointer position after it,
		// so a drag sent in one burst would press where it ends. The
		// release waits until the application drew the last move.
		return s.hold(btnLeft, func() error {
			if err := s.awaitRead(ctx); err != nil {
				return err
			}
			for _, q := range kit.DragPath(p) {
				if err := moveTo(q.X, q.Y); err != nil {
					return err
				}
				if err := s.awaitRead(ctx); err != nil {
					return err
				}
			}
			return kit.AwaitDrawn(ctx, linuxhost.PollInterval, s.loops.damage.count)
		})
	case gui.Wheel:
		if len(p) != 3 {
			return errors.New("wheel needs three values")
		}
		return s.dev.wheel(p[2])
	case gui.Click:
		return s.clicks(in)
	default:
		return fmt.Errorf("unknown input %q", in.Kind)
	}
}

// enter moves the pointer into the addressed window next to (x, y) when
// the last pointer action left it over another window or none. sway reports
// the point a pointer enters a surface at with wl_pointer.enter alone, and
// a toolkit such as gpui hovers only on wl_pointer.motion; the move from the
// neighbour gives the window the motion to (x, y) a mouse moved there gives.
func (s *session) enter(client rect, x, y int, moveTo func(x, y int) error) error {
	id := s.windows.addressed()
	if s.lastInput.pointerOver == id {
		return nil
	}
	if x < 0 || y < 0 || x >= client.Width || y >= client.Height {
		return nil
	}
	if n, ok := entry(client, x, y); ok {
		if err := moveTo(n.X, n.Y); err != nil {
			return err
		}
	}
	s.lastInput.pointerOver = id
	return nil
}

// entry returns a point of the client area beside (x, y); ok is false
// when the area is that one pixel.
func entry(client rect, x, y int) (image.Point, bool) {
	for _, d := range []image.Point{{X: -1}, {X: 1}, {Y: -1}, {Y: 1}} {
		n := image.Pt(x+d.X, y+d.Y)
		if n.X >= 0 && n.Y >= 0 && n.X < client.Width && n.Y < client.Height {
			return n, true
		}
	}
	return image.Point{}, false
}

func (s *session) clicks(in gui.Input) error {
	button := uint32(btnLeft)
	switch in.Button {
	case gui.Right:
		button = btnRight
	case gui.Middle:
		button = btnMiddle
	}
	count := max(in.Count, 1)
	for i := range count {
		if i > 0 {
			s.dev.advance(clickGapMS * time.Millisecond)
		}
		if err := s.hold(button, func() error { return nil }); err != nil {
			return err
		}
	}
	return nil
}

// hold presses button, runs during and releases the button also when
// during fails.
func (s *session) hold(button uint32, during func() error) error {
	if err := s.dev.button(button, statePressed); err != nil {
		return err
	}
	err := during()
	return errors.Join(err, s.dev.button(button, stateReleased))
}

// AwaitInputRead returns once sway has handled every input kago sent, the
// application has read every byte sway queued for it since the input began
// and then stopped running on a CPU as awaitHandled describes. A connection
// still holding only the bytes it held before, which received none of the
// input, does not hold the wait.
func (s *session) AwaitInputRead(ctx context.Context) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		if err := s.awaitRead(ctx); err != nil || s.App == nil {
			return err
		}
		return s.awaitHandled(ctx)
	})
}

// awaitRead is the read part of AwaitInputRead, within an operation that
// holds the session.
func (s *session) awaitRead(ctx context.Context) error {
	// The first roundtrip proves sway handled the input; the second ends
	// after the event loop iteration that flushed the resulting events
	// to every client.
	for range 2 {
		if err := s.wl.Roundtrip(ctx); err != nil {
			return err
		}
	}
	if s.App == nil {
		return nil
	}
	return kit.Poll(ctx, linuxhost.PollInterval, func() (bool, error) {
		queues, err := s.inputQueues(ctx)
		return err == nil && !unreadInput(queues, s.lastInput.queuedBefore), err
	}, func(err error) error { return fmt.Errorf("the application did not read its input: %w", err) })
}

// inputQueues returns the bytes queued for the application on each of its
// connections to sway.
func (s *session) inputQueues(ctx context.Context) (map[uint32]uint32, error) {
	members, err := linuxhost.GroupMembers(ctx, "/proc", s.App.PID())
	if err != nil {
		return nil, err
	}
	sockets, err := unixSockets()
	if err != nil {
		return nil, err
	}
	return inputQueues(sockets, socketInodes(members), socketInodes([]int{s.Compositor.PID()})), nil
}

// Capture returns the selected window's client area as the output shows
// it, with every window above it. It waits for the window as target does.
func (s *session) Capture(ctx context.Context) (img *image.RGBA, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		client, err := s.target(ctx)
		if err != nil {
			return err
		}
		visible := clip(client, rect{Width: s.Width, Height: s.Height})
		if visible.Width <= 0 || visible.Height <= 0 {
			return fmt.Errorf("the selected window %dx%d+%d+%d lies outside the output", client.Width, client.Height, client.X, client.Y)
		}
		img, err = s.screen.capture(ctx, visible)
		return err
	})
	return img, err
}

func clip(r, bounds rect) rect {
	x0, y0 := max(r.X, bounds.X), max(r.Y, bounds.Y)
	x1, y1 := min(r.X+r.Width, bounds.X+bounds.Width), min(r.Y+r.Height, bounds.Y+bounds.Height)
	return rect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
}
