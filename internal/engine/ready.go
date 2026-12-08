package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/nao1215/kago/internal/spec"
)

// waitFile waits until the probe's file in work holds for its stable_for.
func waitFile(ctx context.Context, work *workdir, p spec.Probe) (_ time.Time, err error) {
	w, err := newFileWait(work, p, false)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { err = errors.Join(err, w.close()) }()
	return w.wait(ctx)
}

// fileWait watches one probe file. Created before a measured input, it
// requires a write to the file, or a read of it not holding, before it accepts
// the file holding, so a value left from before the input cannot end the wait:
// it waits for that first transition until the timeout, and only then for the
// hold.
//
// A probe file that is a relative symbolic link staying in the workdir is
// watched at its target too, so a write to the target, which changes nothing
// in the link's own directory, ends the wait as a write to the file does.
type fileWait struct {
	watcher *fsnotify.Watcher
	state   fileHold
	// target is the file the probe path leads to through symbolic links.
	target string
}

func newFileWait(work *workdir, p spec.Probe, requireChange bool) (*fileWait, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	timer := time.NewTimer(p.Hold)
	timer.Stop()
	w := &fileWait{watcher: watcher, state: fileHold{work: work, probe: p, timer: timer, requireChange: requireChange}}
	if err := w.watch(); err != nil {
		return nil, errors.Join(fmt.Errorf("%s.file directory: %w", p.Scope, err), w.close())
	}
	return w, nil
}

// watch watches the nearest existing directories above the probe file and
// above the file it leads to now.
func (r *fileWait) watch() error {
	path := r.state.probe.Path
	r.target = r.state.work.target(path)
	if err := watchParent(r.watcher, path); err != nil {
		return err
	}
	if r.target == path {
		return nil
	}
	return watchParent(r.watcher, r.target)
}

// close stops the hold timer and the watcher.
func (r *fileWait) close() error {
	r.state.timer.Stop()
	return r.watcher.Close()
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
				return r.state.since, nil
			}
		}
	}
}

func (r *fileWait) observe(event fsnotify.Event) error {
	if !fileEvent(event.Name, r.state.probe.Path) && !fileEvent(event.Name, r.target) {
		return nil
	}
	// The event can have created a parent or retargeted a link.
	if err := r.watch(); err != nil {
		return err
	}
	// Any intervening write invalidates continuity even if the final text agrees.
	r.state.changed = true
	r.state.timer.Stop()
	r.state.clock = nil
	return r.state.check()
}

// probeLimit bounds a read of a probe file: an application reports its state
// in a few bytes.
const probeLimit = 1 << 20

// fileHold tracks how long the probe file has held without interruption, and
// whether it was written or read not holding since the watch started.
type fileHold struct {
	since                  time.Time
	requireChange, changed bool
	observed               string
	work                   *workdir
	probe                  spec.Probe
	timer                  *time.Timer
	clock                  <-chan time.Time
}

func (s *fileHold) check() error {
	data, err := s.work.read(s.probe.Path, probeLimit)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	s.observed = "<missing>"
	if err == nil {
		s.observed = string(data[:min(len(data), 256)])
	}
	if err == nil && s.probe.Holds(string(data)) {
		// The value from before the input holds no hold: the wait goes on
		// until the application writes the file.
		if s.requireChange && !s.changed {
			return nil
		}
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
func alreadyHeld(work *workdir, p spec.Probe) (bool, error) {
	data, err := work.read(p.Path, probeLimit)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	written, err := work.modTime(p.Path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return p.Holds(string(data)) && time.Since(written) >= p.Hold, nil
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

// awaitReady holds a shot until app.ready holds again, so an application that
// reports readiness is never captured while it reports being busy. The file
// must hold for its stable_for, and when it did not hold or was written while
// kago watched, the screen settles and the file is checked again, so the
// capture follows the repaint that ended the busy period. Earlier input is
// already read and settled, so a value left from before the input is the
// application's current state; input sent without settling is fenced first.
// The whole wait is bounded by app.ready's timeout.
func (e *execution) awaitReady(ctx context.Context, t *Trace) error {
	if e.ready == nil {
		return nil
	}
	p, err := e.resolveProbe(*e.ready)
	if err != nil {
		return err
	}
	t.Reason = "app.ready"
	ctx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	if err := e.fenceInput(ctx, p.Timeout); err != nil {
		return fmt.Errorf("shot: %w", err)
	}
	for {
		w, err := newFileWait(e.work, p, false)
		if err != nil {
			return err
		}
		_, err = w.wait(ctx)
		changed := w.state.changed
		closeErr := w.close()
		if err != nil {
			return errors.Join(fmt.Errorf("shot: %w", err), closeErr)
		}
		if closeErr != nil {
			return closeErr
		}
		if !changed {
			return nil
		}
		if err := e.stable(ctx, e.settling); err != nil {
			return err
		}
	}
}

// readyForInput holds an input until app.ready holds, because an application
// that reports being busy may drop the input or apply it to the state it is
// leaving. A file that holds and was last written at least stable_for ago has
// held that long, so the input goes at once and keys pressed in a row cost a
// file read each. Shots do not take this shortcut: their approved images were
// taken after the full hold, and tooltips that appear a moment after the
// pointer rests depend on that timing. Input sent before without settling is
// fenced first, so the file answers it. The wait is bounded by app.ready's timeout.
func (e *execution) readyForInput(ctx context.Context) error {
	if e.ready == nil {
		return nil
	}
	p, err := e.resolveProbe(*e.ready)
	if err != nil {
		return err
	}
	if err := e.fenceInput(ctx, p.Timeout); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	if ok, err := alreadyHeld(e.work, p); err != nil || ok {
		return err
	}
	if _, err := waitFile(ctx, e.work, p); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	return nil
}

// fenceInput waits, at most timeout, until the application has read the input
// delivered since it last did. Settling after input fences on its own; input
// with after_input: false leaves its fence to the next operation that reads
// the application's state from a file, so a value written before the input
// cannot pass for the answer to it.
func (e *execution) fenceInput(ctx context.Context, timeout time.Duration) error {
	if !e.unread {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := e.device.AwaitInputRead(ctx); err != nil {
		return err
	}
	e.unread = false
	return nil
}

// resolveProbe expands the probe's file and text and resolves the file in the scenario workdir.
func (e *execution) resolveProbe(p spec.Probe) (spec.Probe, error) {
	file, err := e.resolvePath(p.Scope+".file", "workdir_file", e.expandField("file", p.Path))
	if err != nil {
		return p, err
	}
	p.Path = file
	if p.Equals != nil {
		equals := e.expandField("equals", *p.Equals)
		p.Equals = &equals
	}
	return p, nil
}
