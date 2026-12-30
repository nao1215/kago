//go:build linux

package wayland

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
	"github.com/nao1215/kago/internal/wlwire"
)

// watcher signals every repaint of the output. It holds its own Wayland
// connection and copies the output's top-left pixel with copy_with_damage,
// which the compositor answers only after the output changed anywhere, so it
// waits without polling and copies four bytes a repaint into one buffer it
// keeps.
type watcher struct {
	w      *wlwire.Client
	c      *capturer
	events atomic.Uint64
}

// watchDamage connects within ctx; run then signals changes until close.
func watchDamage(ctx context.Context, runtimeDir, display string) (*watcher, error) {
	w, err := wlwire.Connect(ctx, runtimeDir, display)
	if err != nil {
		return nil, err
	}
	c, err := openCapture(w)
	if err == nil {
		c.frames = &frameCache{}
		err = w.Roundtrip(ctx)
	}
	if err != nil {
		return nil, errors.Join(err, w.Close())
	}
	return &watcher{w: w, c: c}, nil
}

// run copies frames until a copy fails, which closing the connection
// causes, and returns the failure.
func (dw *watcher) run(changes chan<- struct{}) (err error) {
	defer func() {
		if dw.c.frames.buffer != nil {
			err = errors.Join(err, dw.c.frames.buffer.Unmap())
		}
	}()
	// sway answers a copy of any region of the output with damage
	// anywhere on it, so one pixel tells every repaint.
	request := func(frame uint32) *wlwire.Args {
		return (&wlwire.Args{}).Uint(frame).Int(0).Uint(dw.c.output).Int(0).Int(0).Int(1).Int(1)
	}
	for {
		err := dw.c.copyFrame(context.Background(), screencopyCaptureRegion, request, frameCopyWithDamage, func(*frameShape, []byte) {})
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
