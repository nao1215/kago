package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/result"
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
// Only a regular file holds, as for atago's services[].ready.file: a
// symbolic link, a directory or a FIFO at the path keeps the wait going, and
// the timeout names it.
type fileWait struct {
	watcher *fsnotify.Watcher
	// watched holds the directories in the watcher, less those that may be gone.
	watched map[string]bool
	state   fileHold
}

func newFileWait(work *workdir, p spec.Probe, requireChange bool) (*fileWait, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	timer := time.NewTimer(p.Hold)
	timer.Stop()
	w := &fileWait{watcher: watcher, watched: map[string]bool{}, state: fileHold{work: work, probe: p, timer: timer, requireChange: requireChange}}
	if err := w.watch(); err != nil {
		return nil, errors.Join(fmt.Errorf("%s.file directory: %w", p.Scope, err), w.close())
	}
	return w, nil
}

// watch watches the nearest existing directory above the probe file, unless
// the watcher already does: adding a directory twice made fsnotify start a
// second read into the buffer of the first on Windows, which it reported as
// missed events ("assumed buffer larger than it is").
func (r *fileWait) watch() error {
	dir := filepath.Dir(r.state.probe.Path)
	for !r.watched[dir] {
		err := r.watcher.Add(dir)
		if err == nil {
			r.watched[dir] = true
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
	return nil
}

// closeLimit bounds the end of a watcher.
const closeLimit = 2 * time.Second

// close stops the hold timer and the watcher. On Windows, a watcher that
// reports an error at that moment never answers its Close: the error takes
// the message meant for it (fsnotify v1.10.1, sendError). The wait has its
// result by then, so close gives such a watcher up instead of hanging.
func (r *fileWait) close() error {
	r.state.timer.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), closeLimit)
	defer cancel()
	err := r.apart(ctx, r.watcher.Close, func(fsnotify.Event) {}, func(error) {})
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// apart runs call, which adds to the watcher or closes it, and passes on
// what the watcher sends until call returns or ctx ends. On Windows, one
// goroutine of the watcher both sends events and errors and answers such
// calls, so a caller that only waited for the answer while a send waited for
// the caller hung for good, past every timeout.
func (r *fileWait) apart(ctx context.Context, call func() error, event func(fsnotify.Event), failure func(error)) error {
	done := make(chan error, 1)
	go func() { done <- call() }()
	events, failures := r.watcher.Events, r.watcher.Errors
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case e, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			event(e)
		case err, ok := <-failures:
			if !ok {
				failures = nil
				continue
			}
			failure(err)
		}
	}
}

// rewatch watches the nearest existing directory above the probe file after
// event named one of its parents, and again when another such event came
// meanwhile.
func (r *fileWait) rewatch(ctx context.Context, event fsnotify.Event) error {
	for pending := []fsnotify.Event{event}; len(pending) > 0; {
		for _, e := range pending {
			// The event can be the end of a watched directory or of one above
			// it; one created there again needs a watch of its own.
			if e.Has(fsnotify.Remove | fsnotify.Rename) {
				maps.DeleteFunc(r.watched, func(dir string, _ bool) bool { return fileEvent(e.Name, dir) })
			}
		}
		pending = nil
		var failed error
		err := r.apart(ctx, r.watch, func(e fsnotify.Event) {
			if r.parentEvent(e) {
				pending = append(pending, e)
			}
		}, func(err error) {
			failed = errors.Join(failed, err)
		})
		if err := errors.Join(err, failed); err != nil {
			return err
		}
	}
	return nil
}

// parentEvent reports whether the event names a directory above the probe file.
func (r *fileWait) parentEvent(event fsnotify.Event) bool {
	path := r.state.probe.Path
	return fileEvent(event.Name, path) && filepath.Clean(event.Name) != filepath.Clean(path)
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
			return time.Time{}, r.expired(ctx.Err())
		case err, ok := <-r.watcher.Errors:
			if !ok {
				return time.Time{}, fmt.Errorf("%s.file watcher closed", p.Scope)
			}
			return time.Time{}, err
		case event, ok := <-r.watcher.Events:
			if !ok {
				return time.Time{}, fmt.Errorf("%s.file watcher closed", p.Scope)
			}
			if err := r.observe(ctx, event); err != nil {
				if ctx.Err() != nil {
					// An add given up may still run, so no other event is handled.
					return time.Time{}, r.expired(ctx.Err())
				}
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

// expired says what the wait saw when it ran out of time.
func (r *fileWait) expired(err error) error {
	p := r.state.probe
	if r.state.requireChange && !r.state.changed {
		return fmt.Errorf("%s.file %s: the file did not change after the input: %w", p.Scope, p.Path, err)
	}
	return fmt.Errorf("%s.file %s: %w (last observed value: %s)", p.Scope, p.Path, err, r.state.observed)
}

func (r *fileWait) observe(ctx context.Context, event fsnotify.Event) error {
	if !fileEvent(event.Name, r.state.probe.Path) {
		return nil
	}
	// The event can have created a parent. An event of the file itself shows
	// that its directory is watched.
	if r.parentEvent(event) {
		if err := r.rewatch(ctx, event); err != nil {
			return err
		}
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

// probeValue describes a probe file's value for a message: its end quoted,
// or why there is none in angle brackets.
func probeValue(data []byte, absent string) string {
	if absent != "" {
		return "<" + absent + ">"
	}
	return fmt.Sprintf("%q", process.Tail(string(data), process.QuoteLimit))
}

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
	data, absent, err := s.work.readProbe(s.probe.Path, probeLimit)
	if err != nil {
		return err
	}
	s.observed = probeValue(data, absent)
	if absent == "" && s.probe.Holds(string(data)) {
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
	data, absent, err := work.readProbe(p.Path, probeLimit)
	if err != nil || absent != "" {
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

// awaitIdle holds a checkpoint until app.idle holds again, so an application that
// reports being idle is never captured while it reports being busy. The file
// must hold for its stable_for, and when it did not hold or was written while
// kago watched, the screen settles and the file is checked again, so the
// capture follows the repaint that ended the busy period. Earlier input is
// already read and settled, so a value left from before the input is the
// application's current state; input sent without settling is fenced first.
// The whole wait is bounded by app.idle's timeout.
func (e *execution) awaitIdle(ctx context.Context, t *result.Trace) error {
	if e.idle == nil {
		return nil
	}
	p, err := e.resolveProbe(*e.idle)
	if err != nil {
		return err
	}
	t.Reason = "app.idle"
	ctx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	if err := e.fenceInput(ctx, p.Timeout); err != nil {
		return fmt.Errorf("%s: %w", captureKey(t.Step), err)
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
			return errors.Join(fmt.Errorf("%s: %w", captureKey(t.Step), err), closeErr)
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

// idleForInput holds an input until app.idle holds, because an application
// that reports being busy may drop the input or apply it to the state it is
// leaving. A file that holds and was last written at least stable_for ago has
// held that long, so the input goes at once and keys pressed in a row cost a
// file read each. Shots do not take this shortcut: their approved images were
// taken after the full hold, and tooltips that appear a moment after the
// pointer rests depend on that timing. Input sent before without settling is
// fenced first, so the file answers it. The wait is bounded by app.idle's timeout.
func (e *execution) idleForInput(ctx context.Context) error {
	if e.idle == nil {
		return nil
	}
	p, err := e.resolveProbe(*e.idle)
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
