package engine

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

func waitReady(ctx context.Context, signal readiness) (time.Time, error) {
	ready, err := newReadyWait(signal, false)
	if err != nil {
		return time.Time{}, err
	}
	defer ready.close()
	return ready.wait(ctx)
}

type readyWait struct {
	watcher *fsnotify.Watcher
	state   signalHold
}

func newReadyWait(signal readiness, requireChange bool) (*readyWait, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if err := watchSignalParent(watcher, signal.file); err != nil {
		_ = watcher.Close()
		return nil, fmt.Errorf("ready directory: %w", err)
	}
	timer := time.NewTimer(signal.stableFor)
	timer.Stop()
	return &readyWait{watcher: watcher, state: signalHold{signal: signal, timer: timer, requireChange: requireChange}}, nil
}

func (r *readyWait) close() {
	r.state.timer.Stop()
	_ = r.watcher.Close()
}

func (r *readyWait) wait(ctx context.Context) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, r.state.signal.timeout)
	defer cancel()
	if err := r.state.check(); err != nil {
		return time.Time{}, err
	}
	for {
		select {
		case <-ctx.Done():
			if r.state.requireChange && !r.state.changed {
				return time.Time{}, fmt.Errorf("ready %s: no signal change after input: %w", r.state.signal.file, ctx.Err())
			}
			return time.Time{}, fmt.Errorf("ready %s: %w (last observed value: %q)", r.state.signal.file, ctx.Err(), r.state.observed)
		case err, ok := <-r.watcher.Errors:
			if !ok {
				return time.Time{}, fmt.Errorf("ready watcher closed")
			}
			return time.Time{}, err
		case event, ok := <-r.watcher.Events:
			if !ok {
				return time.Time{}, fmt.Errorf("ready watcher closed")
			}
			if err := r.observe(event); err != nil {
				return time.Time{}, err
			}
		case <-r.state.clock:
			if err := r.state.check(); err != nil {
				return time.Time{}, err
			}
			if r.state.clock != nil {
				if r.state.requireChange && !r.state.changed {
					return time.Time{}, fmt.Errorf("no signal change after input: ready value was already present")
				}
				return r.state.since, nil
			}
		}
	}
}

func (r *readyWait) observe(event fsnotify.Event) error {
	if !signalEvent(event.Name, r.state.signal.file) {
		return nil
	}
	if err := watchSignalParent(r.watcher, r.state.signal.file); err != nil {
		return err
	}
	// Any intervening write invalidates continuity even if the final text agrees.
	r.state.timer.Stop()
	r.state.clock = nil
	return r.state.check()
}

func waitDuration(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type signalHold struct {
	since                  time.Time
	requireChange, changed bool
	observed               string
	signal                 readiness
	timer                  *time.Timer
	clock                  <-chan time.Time
}

func (s *signalHold) check() error {
	data, err := os.ReadFile(s.signal.file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	s.observed = "<missing>"
	if err == nil {
		s.observed = string(data[:min(len(data), 256)])
	}
	if err == nil && s.signal.holds(string(data)) {
		if s.clock == nil {
			s.since = time.Now()
			s.timer.Reset(s.signal.stableFor)
			s.clock = s.timer.C
		}
	} else {
		s.changed = true
		s.timer.Stop()
		s.clock = nil
	}
	return nil
}

// holds reports whether content makes the probe ready: equal to equals with
// atago's equals normalization, or non-empty when equals is empty.
func (r readiness) holds(content string) bool {
	if r.equals == "" {
		return content != ""
	}
	fold := func(s string) string { return strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n") }
	return fold(content) == fold(r.equals)
}

func signalEvent(event, path string) bool {
	event = filepath.Clean(event)
	path = filepath.Clean(path)
	return event == path || strings.HasPrefix(path, event+string(filepath.Separator))
}
func watchSignalParent(watcher *fsnotify.Watcher, path string) error {
	dir := filepath.Dir(path)
	for {
		err := watcher.Add(dir)
		if err == nil {
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return err
		}
		dir = parent
	}
}

// WaitStable requires unchanged visible pixels for quiet, inspecting each received notification.
func WaitStable(ctx context.Context, changes <-chan struct{}, capture func(context.Context) (*image.RGBA, error), masks [][]int, quiet, timeout time.Duration) error {
	_, err := settle(ctx, changes, capture, masks, quiet, timeout, nil, time.Now())
	return err
}

func settle(ctx context.Context, changes <-chan struct{}, capture func(context.Context) (*image.RGBA, error), masks [][]int, quiet, timeout time.Duration, previous *image.RGBA, last time.Time) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if previous == nil {
		var err error
		previous, err = capture(ctx)
		if err != nil {
			return last, err
		}
	}
	quietClock := time.NewTimer(quiet)
	defer quietClock.Stop()
	inspect := func() (bool, error) {
		current, err := capture(ctx)
		if err != nil {
			return false, err
		}
		captured := time.Now()
		// A resize is a visible change: compositors may adjust a new window before it settles.
		if previous.Rect.Size() != current.Rect.Size() {
			last, previous = captured, current
			return true, nil
		}
		result, err := Compare(previous, current, masks, 0, 0)
		if err == nil && !result.Match {
			last = captured
		}
		previous = current
		return !result.Match, err
	}
	for {
		select {
		case <-ctx.Done():
			return last, fmt.Errorf("stable: %w", ctx.Err())
		case _, ok := <-changes:
			if !ok {
				return last, fmt.Errorf("driver notification stream closed")
			}
			// Delaying this capture can miss a frame that changes and changes back.
			changed, err := inspect()
			if err != nil {
				return last, err
			}
			if changed {
				quietClock.Reset(quiet)
			}
		case <-quietClock.C:
			// Inspect once more so damage queued at the deadline cannot hide a visible change.
			changed, err := inspect()
			if err != nil {
				return last, err
			}
			if !changed {
				return last, nil
			}
			quietClock.Reset(quiet)
		}
	}
}
