//go:build linux

package wayland

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/nao1215/kago/internal/driver/linuxhost"
	"github.com/nao1215/kago/internal/wlwire"
)

// watcher signals every repaint of the output. It holds its own Wayland
// connection and copies the whole output with copy_with_damage, which the
// compositor answers only after the output changed, so it waits without
// polling.
type watcher struct {
	w      *wlwire.Client
	d      *devices
	events atomic.Uint64
}

// watchDamage connects within ctx; run then signals changes until close.
func watchDamage(ctx context.Context, runtimeDir, display string) (*watcher, error) {
	w, err := wlwire.Connect(ctx, runtimeDir, display)
	if err != nil {
		return nil, err
	}
	d, err := openCapture(w)
	if err == nil {
		err = w.Roundtrip(ctx)
	}
	if err != nil {
		return nil, errors.Join(err, w.Close())
	}
	return &watcher{w: w, d: d}, nil
}

// run copies frames until a copy fails, which closing the connection
// causes, and returns the failure.
func (dw *watcher) run(changes chan<- struct{}) error {
	request := func(frame uint32) *wlwire.Args { return (&wlwire.Args{}).Uint(frame).Int(0).Uint(dw.d.output) }
	for {
		err := dw.d.copyFrame(context.Background(), screencopyCaptureOutput, request, frameCopyWithDamage, func(*frameShape, []byte) {})
		if err != nil {
			return fmt.Errorf("output damage: %w", err)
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
func (dw *watcher) close() error { return linuxhost.IgnoreClosed(dw.w.Close()) }
