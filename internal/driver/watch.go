package driver

import (
	"context"
	"errors"
)

// Watch runs a driver's sampling goroutine and owns the Changes channel it
// signals: NewWatch makes the channel, so the driver can pass Notify to
// hooks before Start, Start runs the sampling until Stop, and Stop waits
// for the goroutine, which closes Changes as it returns.
type Watch struct {
	changes chan struct{}
	// stop ends the sampling's context; done closes after Changes did.
	stop context.CancelFunc
	done chan struct{}
}

// NewWatch returns a Watch whose Changes holds one pending signal.
func NewWatch() Watch { return Watch{changes: make(chan struct{}, 1)} }

// Changes reports the signals of Notify; it closes when the sampling ended.
func (w *Watch) Changes() <-chan struct{} { return w.changes }

// Notify signals Changes without blocking; one pending signal covers many changes.
func (w *Watch) Notify() {
	select {
	case w.changes <- struct{}{}:
	default:
	}
}

// Start runs sample on a goroutine of its own until Stop, with a context
// that keeps ctx's values but not its end. When sample returns for another
// reason than Stop, Changes gets one more signal, so a waiting engine
// wakes; then Changes closes.
func (w *Watch) Start(ctx context.Context, sample func(context.Context) error) {
	watch, stop := context.WithCancel(context.WithoutCancel(ctx))
	w.stop, w.done = stop, make(chan struct{})
	go func() {
		defer close(w.done)
		defer close(w.changes)
		if err := sample(watch); !errors.Is(err, context.Canceled) {
			w.Notify()
		}
	}()
}

// Stop ends the sampling and waits until its goroutine returned and
// Changes closed.
func (w *Watch) Stop() {
	w.stop()
	<-w.done
}
