//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/shape"
	"github.com/jezek/xgb/xproto"
)

// eventLoop holds what the event goroutine shares with step operations;
// each field synchronizes itself.
type eventLoop struct {
	// changes reports a change of a window the application shows.
	changes chan struct{}
	// done closes when the event goroutine returned.
	done         chan struct{}
	replies      replies
	destroyed    destroyed
	mapped       mapped
	repairs      repairs
	damageEvents atomic.Uint64
}

// events reads the display's events until the connection ends. It runs the
// border repairs it registers on a worker of its own and stops that worker
// before it closes the loop's changes and done.
func (s *session) events() {
	defer close(s.loop.done)
	defer close(s.loop.changes)
	stop, repaired := make(chan struct{}), make(chan struct{})
	go s.repairLoop(stop, repaired)
	defer func() {
		close(stop)
		<-repaired
	}()
	borders := map[xproto.Window]uint16{}
	for {
		event, err := s.conn.WaitForEvent()
		if err != nil || event == nil {
			return
		}
		if _, ok := event.(xproto.MappingNotifyEvent); ok {
			s.keyboard.epoch.Add(1)
		}
		if message, ok := event.(xproto.ClientMessageEvent); ok {
			s.answer(message)
			continue
		}
		switch e := event.(type) {
		case xproto.CreateNotifyEvent:
			if e.Parent == s.root {
				borders[e.Window] = e.BorderWidth
			}
			continue
		case xproto.ConfigureNotifyEvent:
			if e.Event == s.root && borderChanged(borders, e.Window, e.BorderWidth) {
				// Registered before the change is published, so capture
				// waits for the repair the change announces.
				s.loop.repairs.add(e.Window)
			}
		case xproto.DestroyNotifyEvent:
			delete(borders, e.Window)
			s.loop.destroyed.add(e.Window)
		case damage.NotifyEvent:
			s.loop.damageEvents.Add(1)
		case shape.NotifyEvent:
		case xproto.MapNotifyEvent:
			if e.Event == s.root {
				s.loop.mapped.add(e.Window)
			}
		case xproto.UnmapNotifyEvent, xproto.PropertyNotifyEvent:
		default:
			continue
		}
		select {
		case s.loop.changes <- struct{}{}:
		default:
		}
	}
}

// answer hands a client message that answers kago to the operation waiting
// for it: a client's _NET_WM_PING reply, which names the pinged window and
// carries kago's token, or the message syncEvents sends kago's own window.
func (s *session) answer(message xproto.ClientMessageEvent) {
	if message.Format != 32 {
		return
	}
	data := message.Data.Data32
	switch {
	case message.Type == s.atoms.sync && message.Window == s.owner:
		s.loop.replies.deliver(replyKey{window: s.owner, token: data[0]})
	case message.Type == s.atoms.wmProtocols && xproto.Atom(data[0]) == s.atoms.netWmPing:
		s.loop.replies.deliver(replyKey{window: xproto.Window(data[2]), token: data[1]})
	}
}

// syncEvents returns once the event loop has handled every event the server
// sent before the call: it sends kago's own window a client message, which
// the server delivers after them, and waits for the loop to read it.
func (s *session) syncEvents(ctx context.Context) error {
	token, handled, forget := s.loop.replies.expect(s.owner)
	defer forget()
	event := xproto.ClientMessageEvent{Format: 32, Window: s.owner, Type: s.atoms.sync, Data: xproto.ClientMessageDataUnionData32New([]uint32{token, 0, 0, 0, 0})}
	if err := xproto.SendEventChecked(s.conn, false, s.owner, xproto.EventMaskNoEvent, string(event.Bytes())).Check(); err != nil {
		return err
	}
	select {
	case <-handled:
		return nil
	case <-s.loop.done:
		return errors.New("the X11 event loop ended")
	case <-ctx.Done():
		return fmt.Errorf("waiting for the X11 event loop: %w", ctx.Err())
	}
}

// destroyed collects the windows the event loop saw destroyed until a step
// operation forgets their state. Only step operations read and write the
// per-window maps; the event loop writes only here.
type destroyed struct {
	mu      sync.Mutex
	windows []xproto.Window
}

func (d *destroyed) add(window xproto.Window) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.windows = append(d.windows, window)
}

func (d *destroyed) take() []xproto.Window {
	d.mu.Lock()
	defer d.mu.Unlock()
	windows := d.windows
	d.windows = nil
	return windows
}

// mapped numbers the top-level windows the event loop saw mapped, so an
// operation can ask which were mapped after a point it marked. It keeps the
// last mappedKept of them; an operation asks about a few at most.
type mapped struct {
	mu      sync.Mutex
	count   uint64
	windows []xproto.Window
}

const mappedKept = 64

func (m *mapped) add(window xproto.Window) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.count++
	m.windows = append(m.windows, window)
	if len(m.windows) > mappedKept {
		m.windows = m.windows[len(m.windows)-mappedKept:]
	}
}

// mark returns the number of windows mapped so far.
func (m *mapped) mark() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.count
}

// since returns the windows mapped after mark, oldest first, as far as it
// still keeps them.
func (m *mapped) since(mark uint64) []xproto.Window {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := min(m.count-mark, uint64(len(m.windows)))
	return slices.Clone(m.windows[uint64(len(m.windows))-n:])
}

// forgetDestroyed drops the per-window state of every window destroyed
// before the last syncEvents. A window that reuses the id of a destroyed one
// starts afresh: the server destroyed the damage object with the old window,
// and the new one was neither sized, remapped nor given up on. A destroyed
// subject, selected client or input recipient is forgotten too, so a window
// that reuses its id is identified again through the subject filters
// instead of keeping the old window's role.
func (s *session) forgetDestroyed() {
	for _, window := range s.loop.destroyed.take() {
		s.windows.forget(window)
		s.sel.forget(window)
		if s.lastInput.recipient == window {
			s.lastInput.recipient = 0
		}
	}
}

// windowSets holds the per-window state that lasts as long as a window.
// Only step operations read and write it; the event loop reports destroyed
// windows through destroyed instead.
type windowSets struct {
	// preexisting holds the windows that existed before the application
	// launched; discovery leaves them out.
	preexisting map[xproto.Window]bool
	// remapped holds the clients kago unmapped and mapped again.
	remapped map[xproto.Window]bool
	// abandoned holds the clients kago stopped waiting for the compositor to list.
	abandoned map[xproto.Window]bool
	// watched holds the windows kago receives damage and shape changes of.
	watched map[xproto.Window]bool
	// tracked holds the windows that report their StructureNotify.
	tracked map[xproto.Window]bool
}

// forget drops the state of window from every set.
func (w *windowSets) forget(window xproto.Window) {
	for _, set := range []map[xproto.Window]bool{w.watched, w.tracked, w.remapped, w.abandoned, w.preexisting} {
		delete(set, window)
	}
}

// currentLifetimes brings the per-window state up to the server's current
// windows: it waits for the event loop to read every DestroyNotify sent so
// far and forgets the state of those windows.
func (s *session) currentLifetimes(ctx context.Context) error {
	if err := s.syncEvents(ctx); err != nil {
		return err
	}
	s.forgetDestroyed()
	return nil
}

// track selects StructureNotify on window once per lifetime, so its
// DestroyNotify reaches the event loop also when it is not a child of the
// root.
func (s *session) track(window xproto.Window) error {
	if s.windows.tracked[window] {
		return nil
	}
	if err := xproto.ChangeWindowAttributesChecked(s.conn, window, xproto.CwEventMask, []uint32{xproto.EventMaskStructureNotify}).Check(); err != nil {
		return err
	}
	s.windows.tracked[window] = true
	return nil
}

// replyKey identifies an answer kago waits for: the window a client message
// names and the token kago chose for it.
type replyKey struct {
	window xproto.Window
	token  uint32
}

// replies hands the client messages that answer kago's requests to the
// operation waiting for each one. An operation registers its key before it
// sends the request, so its answer cannot arrive unregistered, and an answer
// nobody waits for, such as a reply to another client's ping or to a ping
// that timed out, is dropped without taking the place of another.
type replies struct {
	mu      sync.Mutex
	token   uint32
	waiting map[replyKey]chan struct{}
}

// expect registers a new token for window. It returns the token, a channel
// that closes when the answer arrives, and forget, which unregisters it.
func (r *replies) expect(window xproto.Window) (uint32, <-chan struct{}, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.waiting == nil {
		r.waiting = map[replyKey]chan struct{}{}
	}
	r.token++
	key, done := replyKey{window: window, token: r.token}, make(chan struct{})
	r.waiting[key] = done
	return key.token, done, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.waiting, key)
	}
}

// deliver completes the request registered for key, if any.
func (r *replies) deliver(key replyKey) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if done, ok := r.waiting[key]; ok {
		close(done)
		delete(r.waiting, key)
	}
}

// borderChanged records the border width of a top-level window and reports
// whether a known width changed.
func borderChanged(borders map[xproto.Window]uint16, window xproto.Window, width uint16) bool {
	old, known := borders[window]
	borders[window] = width
	return known && old != width
}

// repaint exposes window and every descendant so their clients paint again.
//
// XWayland flips a window-sized Present pixmap onto a top-level window even
// while the window still has an X11 border. When the window manager then
// removes the border, which moves the interior by the border width, XWayland
// shows the window black, in GetImage and on the compositor alike, and the
// client's next frame does not restore it. labwc removes the default
// one-pixel border of Xt clients such as xeyes right after they map, which
// races with their first flip. ClearArea with exposures set, sent after kago
// reads the ConfigureNotify, makes the clients paint a frame that stays.
// A window that is gone or input-only (BadWindow, BadDrawable, BadMatch)
// needs no repaint; every other error is returned.
func (s *session) repaint(window xproto.Window) error {
	if err := xproto.ClearAreaChecked(s.conn, true, window, 0, 0, 0, 0).Check(); err != nil && !vanishedWindow(err) {
		return err
	}
	tree, err := xproto.QueryTree(s.conn, window).Reply()
	if vanishedWindow(err) {
		return nil
	}
	if err != nil {
		return err
	}
	failures := make([]error, 0, len(tree.Children))
	for _, child := range tree.Children {
		failures = append(failures, s.repaint(child))
	}
	return errors.Join(failures...)
}

// repairs orders the border repairs the event loop registers. The worker
// takes them in order; capture waits until none is pending.
type repairs struct {
	mu    sync.Mutex
	queue []xproto.Window
	wake  chan struct{}
	// idle is closed when the last pending repair finished; nil while none
	// is pending.
	idle chan struct{}
	err  error
}

// signal returns the channel that wakes the worker.
func (r *repairs) signal() chan struct{} {
	if r.wake == nil {
		r.wake = make(chan struct{}, 1)
	}
	return r.wake
}

// add registers a repair of window.
func (r *repairs) add(window xproto.Window) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queue) == 0 {
		r.idle = make(chan struct{})
	}
	r.queue = append(r.queue, window)
	select {
	case r.signal() <- struct{}{}:
	default:
	}
}

// next returns the oldest pending repair, waiting for one until stop closes
// with none pending.
func (r *repairs) next(stop <-chan struct{}) (xproto.Window, bool) {
	for {
		r.mu.Lock()
		wake := r.signal()
		if len(r.queue) > 0 {
			window := r.queue[0]
			r.mu.Unlock()
			return window, true
		}
		r.mu.Unlock()
		select {
		case <-wake:
		case <-stop:
			r.mu.Lock()
			pending := len(r.queue)
			r.mu.Unlock()
			if pending == 0 {
				return 0, false
			}
		}
	}
}

// finish records the outcome of the oldest pending repair, of window.
func (r *repairs) finish(window xproto.Window, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.err = errors.Join(r.err, fmt.Errorf("repaint window %d after its border changed: %w", window, err))
	}
	r.queue = r.queue[1:]
	if len(r.queue) == 0 {
		close(r.idle)
		r.idle = nil
	}
}

// settled waits until no repair is pending and returns and clears the
// failures recorded since the last call; a failed repair can leave the next
// frame black. A repair registered after the one it waited for finished, and
// before it woke, is waited for too.
func (r *repairs) settled(ctx context.Context) error {
	for {
		r.mu.Lock()
		idle := r.idle
		if idle == nil {
			err := r.err
			r.err = nil
			r.mu.Unlock()
			return err
		}
		r.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
			return fmt.Errorf("waiting for the repaint after a border change: %w", ctx.Err())
		}
	}
}

// repairLoop repaints the registered windows in order until stop closes and
// none is pending, then closes done.
func (s *session) repairLoop(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	for {
		window, ok := s.loop.repairs.next(stop)
		if !ok {
			return
		}
		s.loop.repairs.finish(window, s.repaint(window))
	}
}
