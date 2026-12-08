//go:build linux

package wayland

import (
	"context"
	"errors"
	"sync/atomic"
)

// watcher signals every repaint of the output. It holds its own Wayland
// connection and copies the whole output with copy_with_damage, which the
// compositor answers only after the output changed, so it waits without
// polling.
type watcher struct {
	w      *client
	events atomic.Uint64
	// done closes when run returns; run always ends with the read error of
	// the closed connection.
	done chan struct{}
}

// watchDamage connects within ctx and signals changes until close.
func watchDamage(ctx context.Context, runtimeDir, display string, changes chan<- struct{}) (*watcher, error) {
	w, err := connect(ctx, runtimeDir, display)
	if err != nil {
		return nil, err
	}
	d, err := openCapture(w)
	if err == nil {
		err = w.roundtrip(ctx)
	}
	if err != nil {
		return nil, errors.Join(err, w.close())
	}
	dw := &watcher{w: w, done: make(chan struct{})}
	go func() {
		defer close(dw.done)
		dw.run(d, changes)
	}()
	return dw, nil
}

// run copies frames until a copy fails, which closing the connection
// causes. A copy that fails while the session runs stops the change
// notifications; settling then accepts the last frame after its quiet
// interval, as with an application that stopped painting.
func (dw *watcher) run(d *devices, changes chan<- struct{}) {
	request := func(frame uint32) *args { return (&args{}).uint(frame).int(0).uint(d.output) }
	for {
		err := d.copyFrame(context.Background(), screencopyCaptureOutput, request, frameCopyWithDamage, func(*frameShape, []byte) {})
		if err != nil {
			return
		}
		dw.events.Add(1)
		select {
		case changes <- struct{}{}:
		default:
		}
	}
}

// count is how many repaints the watcher saw.
func (dw *watcher) count() uint64 {
	if dw == nil {
		return 0
	}
	return dw.events.Load()
}

// close ends the connection, which ends run.
func (dw *watcher) close() error {
	err := ignoreClosed(dw.w.close())
	<-dw.done
	return err
}
