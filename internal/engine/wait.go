package engine

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/spec"

	"github.com/fsnotify/fsnotify"
)

// waitFile waits until the probe's file holds for its stable_for.
func waitFile(ctx context.Context, p spec.Probe) (time.Time, error) {
	w, err := newFileWait(p, false)
	if err != nil {
		return time.Time{}, err
	}
	defer w.close()
	return w.wait(ctx)
}

// fileWait watches one probe file. Created before a measured input, it
// requires a write to the file, or a read of it not holding, before it accepts
// the file holding, so a value left from before the input cannot end the wait.
type fileWait struct {
	watcher *fsnotify.Watcher
	state   fileHold
}

func newFileWait(p spec.Probe, requireChange bool) (*fileWait, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if err := watchParent(watcher, p.Path); err != nil {
		_ = watcher.Close()
		return nil, fmt.Errorf("%s.file directory: %w", p.Scope, err)
	}
	timer := time.NewTimer(p.Hold)
	timer.Stop()
	return &fileWait{watcher: watcher, state: fileHold{probe: p, timer: timer, requireChange: requireChange}}, nil
}

func (r *fileWait) close() {
	r.state.timer.Stop()
	_ = r.watcher.Close()
}

func (r *fileWait) wait(ctx context.Context) (time.Time, error) {
	p := r.state.probe
	ctx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	if err := r.state.check(); err != nil {
		return time.Time{}, err
	}
	for {
		select {
		case <-ctx.Done():
			if r.state.requireChange && !r.state.changed {
				return time.Time{}, fmt.Errorf("%s.file %s: the file did not change after the input: %w", p.Scope, p.Path, ctx.Err())
			}
			return time.Time{}, fmt.Errorf("%s.file %s: %w (last observed value: %q)", p.Scope, p.Path, ctx.Err(), r.state.observed)
		case err, ok := <-r.watcher.Errors:
			if !ok {
				return time.Time{}, fmt.Errorf("%s.file watcher closed", p.Scope)
			}
			return time.Time{}, err
		case event, ok := <-r.watcher.Events:
			if !ok {
				return time.Time{}, fmt.Errorf("%s.file watcher closed", p.Scope)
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
					return time.Time{}, fmt.Errorf("%s.file %s: the file already held the value before the input and did not change", p.Scope, p.Path)
				}
				return r.state.since, nil
			}
		}
	}
}

func (r *fileWait) observe(event fsnotify.Event) error {
	if !fileEvent(event.Name, r.state.probe.Path) {
		return nil
	}
	if err := watchParent(r.watcher, r.state.probe.Path); err != nil {
		return err
	}
	// Any intervening write invalidates continuity even if the final text agrees.
	r.state.changed = true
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

// fileHold tracks how long the probe file has held without interruption, and
// whether it was written or read not holding since the watch started.
type fileHold struct {
	since                  time.Time
	requireChange, changed bool
	observed               string
	probe                  spec.Probe
	timer                  *time.Timer
	clock                  <-chan time.Time
}

func (s *fileHold) check() error {
	data, err := os.ReadFile(s.probe.Path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	s.observed = "<missing>"
	if err == nil {
		s.observed = string(data[:min(len(data), 256)])
	}
	if err == nil && s.probe.Holds(string(data)) {
		if s.clock == nil {
			s.since = time.Now()
			s.timer.Reset(s.probe.Hold)
			s.clock = s.timer.C
		}
	} else {
		s.changed = true
		s.timer.Stop()
		s.clock = nil
	}
	return nil
}

// alreadyHeld reports whether the probe's file satisfies the probe and was last
// written at least stable_for ago. The content is read before the
// modification time, so a write in between makes the time recent and the
// answer false.
func alreadyHeld(p spec.Probe) (bool, error) {
	data, err := os.ReadFile(p.Path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	info, err := os.Stat(p.Path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return p.Holds(string(data)) && time.Since(info.ModTime()) >= p.Hold, nil
}

// fileEvent reports whether an event names the file or one of its parents.
func fileEvent(event, path string) bool {
	event = filepath.Clean(event)
	path = filepath.Clean(path)
	return event == path || strings.HasPrefix(path, event+string(filepath.Separator))
}

// watchParent watches the nearest existing directory above path.
func watchParent(watcher *fsnotify.Watcher, path string) error {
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
