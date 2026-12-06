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

func waitReady(ctx context.Context, signal Signal) error {
	hold, _ := duration(signal.Duration, 100*time.Millisecond)
	timeout, _ := duration(signal.Timeout, 60*time.Second)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer func() { _ = watcher.Close() }()
	if err := watchSignalParent(watcher, signal.File); err != nil {
		return fmt.Errorf("ready directory: %w", err)
	}
	timer := time.NewTimer(hold)
	timer.Stop()
	defer timer.Stop()
	state := signalHold{signal: signal, hold: hold, timer: timer}
	if err := state.check(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("ready %s: %w", signal.File, ctx.Err())
		case err, ok := <-watcher.Errors:
			if !ok {
				return fmt.Errorf("ready watcher closed")
			}
			return err
		case event, ok := <-watcher.Events:
			if !ok {
				return fmt.Errorf("ready watcher closed")
			}
			if !signalEvent(event.Name, signal.File) {
				continue
			}
			if err := watchSignalParent(watcher, signal.File); err != nil {
				return err
			}
			// Any intervening write invalidates continuity even if the final text agrees.
			timer.Stop()
			state.clock = nil
			if err := state.check(); err != nil {
				return err
			}
		case <-state.clock:
			if err := state.check(); err != nil {
				return err
			}
			if state.clock != nil {
				return nil
			}
		}
	}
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
	signal Signal
	hold   time.Duration
	timer  *time.Timer
	clock  <-chan time.Time
}

func (s *signalHold) check() error {
	data, err := os.ReadFile(s.signal.File)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && strings.TrimSpace(string(data)) == s.signal.Value {
		if s.clock == nil {
			s.timer.Reset(s.hold)
			s.clock = s.timer.C
		}
	} else {
		s.timer.Stop()
		s.clock = nil
	}
	return nil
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

// WaitStable waits for unchanged visible pixels, sampling only after damage or at the quiet deadline.
func WaitStable(ctx context.Context, changes <-chan struct{}, capture func(context.Context) (*image.RGBA, error), masks [][]int, quiet, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	previous, err := capture(ctx)
	if err != nil {
		return err
	}
	quietClock := time.NewTimer(quiet)
	defer quietClock.Stop()
	sample := time.NewTimer(min(quiet, 50*time.Millisecond))
	sample.Stop()
	defer sample.Stop()
	pending := false
	inspect := func() (bool, error) {
		current, err := capture(ctx)
		if err != nil {
			return false, err
		}
		result, err := Compare(previous, current, masks, 0, 0)
		previous = current
		return !result.Match, err
	}
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("stable: %w", ctx.Err())
		case _, ok := <-changes:
			if !ok {
				return fmt.Errorf("driver notification stream closed")
			}
			if !pending {
				pending = true
				sample.Reset(min(quiet, 50*time.Millisecond))
			}
		case <-sample.C:
			pending = false
			changed, err := inspect()
			if err != nil {
				return err
			}
			if changed {
				quietClock.Reset(quiet)
			}
		case <-quietClock.C:
			// Inspect once more so damage queued at the deadline cannot hide a visible change.
			changed, err := inspect()
			if err != nil {
				return err
			}
			if !changed {
				return nil
			}
			quietClock.Reset(quiet)
		}
	}
}
