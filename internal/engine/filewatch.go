package engine

import (
	"context"

	"github.com/fsnotify/fsnotify"

	"github.com/nao1215/kago/internal/spec"
)

// fileWatcher groups the operations and notifications of one fsnotify watcher.
type fileWatcher struct {
	add, remove func(string) error
	close       func() error
	events      chan fsnotify.Event
	errors      chan error
}

func openFileWait(ctx context.Context, work *workdir, p spec.Probe, requireChange bool) (*fileWait, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	return newFileWait(ctx, work, p, requireChange, fileWatcher{
		add: w.Add, remove: w.Remove, close: w.Close, events: w.Events, errors: w.Errors,
	})
}

// apart runs call, which adds to the watcher or closes it, and passes on
// what the watcher sends until call returns or ctx ends. On Windows, one
// goroutine of the watcher both sends events and errors and answers such
// calls, so a caller that only waited for the answer while a send waited for
// the caller hung for good, past every timeout.
func (w fileWatcher) apart(ctx context.Context, call func() error, event func(fsnotify.Event), failure func(error)) error {
	done := make(chan error, 1)
	go func() { done <- call() }()
	events, failures := w.events, w.errors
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
