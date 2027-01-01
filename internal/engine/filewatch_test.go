package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/nao1215/kago/internal/spec"
)

func quietWatcher() fileWatcher {
	return fileWatcher{
		add:    func(string) error { return nil },
		remove: func(string) error { return nil },
		close:  func() error { return nil },
		events: make(chan fsnotify.Event, 1),
		errors: make(chan error, 1),
	}
}

func fileProbe(t *testing.T) spec.Probe {
	return spec.Probe{Scope: "wait", Path: filepath.Join(t.TempDir(), "busy"), Equals: new("idle"), Hold: 30 * time.Millisecond, Timeout: 500 * time.Millisecond}
}

func writeProbe(t *testing.T, p spec.Probe, value string) {
	t.Helper()
	if err := os.WriteFile(p.Path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

func watchProbe(t *testing.T, p spec.Probe, watcher fileWatcher) *fileWait {
	t.Helper()
	w, err := newFileWait(t.Context(), testWorkdir(t, p.Path), p, false, watcher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.close(); err != nil {
			t.Error(err)
		}
	})
	return w
}

// startProbe returns once the initial read has finished. Each synctest.Wait
// after a notification lets the waiter finish reading before the next write.
func startProbe(t *testing.T, ctx context.Context, w *fileWait) func() time.Time {
	t.Helper()
	var since time.Time
	var err error
	done := make(chan struct{})
	go func() {
		since, err = w.wait(ctx)
		close(done)
	}()
	synctest.Wait()
	return func() time.Time {
		t.Helper()
		<-done
		if err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(since); elapsed != w.state.probe.Hold {
			t.Fatalf("returned %s after the first matching read, want %s", elapsed, w.state.probe.Hold)
		}
		return since
	}
}

func TestFileWaitWithoutNotification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := fileProbe(t)
		writeProbe(t, p, "busy")
		w := watchProbe(t, p, quietWatcher())
		start := time.Now()
		finish := startProbe(t, t.Context(), w)
		<-time.After(40 * time.Millisecond)
		writeProbe(t, p, "idle\n")
		if since := finish().Sub(start); since < 40*time.Millisecond || since > 50*time.Millisecond {
			t.Fatalf("first matching read at %s, want 40ms to 50ms", since)
		}
	})
}

func TestFileWaitEarlyNotification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := fileProbe(t)
		writeProbe(t, p, "busy")
		watcher := quietWatcher()
		w := watchProbe(t, p, watcher)
		finish := startProbe(t, t.Context(), w)
		watcher.events <- fsnotify.Event{Name: p.Path, Op: fsnotify.Write}
		synctest.Wait()
		// The early notification and the first two rechecks still see busy.
		<-time.After(120 * time.Millisecond)
		writeProbe(t, p, "idle")
		finish()
	})
}

func TestFileWaitShortDeadline(t *testing.T) {
	for _, hold := range []time.Duration{0, 30 * time.Millisecond} {
		t.Run(hold.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := fileProbe(t)
				p.Hold = hold
				writeProbe(t, p, "busy")
				ctx, cancel := context.WithTimeout(t.Context(), hold+20*time.Millisecond)
				defer cancel()
				w := watchProbe(t, p, quietWatcher())
				start := time.Now()
				finish := startProbe(t, ctx, w)
				<-time.After(5 * time.Millisecond)
				writeProbe(t, p, "idle")
				if since := finish().Sub(start); since < 5*time.Millisecond || since > 10*time.Millisecond {
					t.Fatalf("first matching read at %s, want 5ms to 10ms", since)
				}
			})
		})
	}
}

func TestFileWaitInitialRead(t *testing.T) {
	for _, when := range []string{"before Add", "after Add"} {
		t.Run(when, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := fileProbe(t)
				if when == "before Add" {
					writeProbe(t, p, "idle")
				}
				w := watchProbe(t, p, quietWatcher())
				if when == "after Add" {
					writeProbe(t, p, "idle")
				}
				start := time.Now()
				finish := startProbe(t, t.Context(), w)
				if since := finish(); !since.Equal(start) {
					t.Fatalf("initial read delayed by %s", since.Sub(start))
				}
			})
		})
	}
}

func TestFileWaitWriteRestartsHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := fileProbe(t)
		writeProbe(t, p, "idle")
		watcher := quietWatcher()
		w := watchProbe(t, p, watcher)
		finish := startProbe(t, t.Context(), w)
		<-time.After(20 * time.Millisecond)
		writeProbe(t, p, "idle")
		written := time.Now()
		watcher.events <- fsnotify.Event{Name: p.Path, Op: fsnotify.Write}
		if since := finish(); !since.Equal(written) {
			t.Fatalf("hold started %s from the write", since.Sub(written))
		}
	})
}

func goneChild(dir string) error {
	path := filepath.Join(dir, "busy.rest")
	return fmt.Errorf("%q: %w", path, &fs.PathError{Op: "lstat", Path: path, Err: syscall.ENOENT})
}

func TestFileWaitGoneChildDuringAdd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { testGoneChild(t, false) })
}

func TestFileWaitGoneChildDuringRewatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { testGoneChild(t, true) })
}

func testGoneChild(t *testing.T, rewatch bool) {
	p := fileProbe(t)
	if rewatch {
		p.Path = filepath.Join(filepath.Dir(p.Path), "state", "busy")
	} else {
		writeProbe(t, p, "busy")
	}
	dir := filepath.Dir(p.Path)
	// Like kqueue, Add leaves a partial watch on failure. Adding it again
	// succeeds without finishing the scan unless Remove ran first.
	var partial, complete bool
	var scans int
	watcher := quietWatcher()
	watcher.add = func(name string) error {
		if _, err := os.Lstat(name); err != nil {
			return err
		}
		if name != dir || partial {
			return nil
		}
		scans++
		if scans == 1 {
			partial = true
			return goneChild(dir)
		}
		complete = true
		return nil
	}
	watcher.remove = func(name string) error {
		if name != dir || !partial {
			return fsnotify.ErrNonExistentWatch
		}
		partial = false
		return nil
	}
	w := watchProbe(t, p, watcher)
	finish := startProbe(t, t.Context(), w)
	if rewatch {
		if !w.watched[filepath.Dir(dir)] || w.watched[dir] {
			t.Fatalf("missing parent: watched %v", w.watched)
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		writeProbe(t, p, "busy")
		watcher.events <- fsnotify.Event{Name: dir, Op: fsnotify.Create}
		synctest.Wait()
	}
	writeProbe(t, p, "idle")
	if complete {
		watcher.events <- fsnotify.Event{Name: p.Path, Op: fsnotify.Write}
	}
	finish()
	if !complete || scans != 2 || !w.watched[dir] {
		t.Fatalf("watched %v after %d scans, complete = %t", w.watched, scans, complete)
	}
}

func TestFileWaitAddErrors(t *testing.T) {
	p := fileProbe(t)
	dir := filepath.Dir(p.Path)
	for name, failure := range map[string]error{
		"permission":      &fs.PathError{Op: "lstat", Path: filepath.Join(dir, "busy.rest"), Err: syscall.EACCES},
		"other operation": &fs.PathError{Op: "open", Path: filepath.Join(dir, "busy.rest"), Err: syscall.ENOENT},
		"nested":          goneChild(filepath.Join(dir, "other")),
		"closed":          fsnotify.ErrClosed,
		"overflow":        fsnotify.ErrEventOverflow,
	} {
		t.Run(name, func(t *testing.T) {
			watcher := quietWatcher()
			watcher.add = func(string) error { return fmt.Errorf("add: %w", failure) }
			watcher.remove = func(string) error { return errors.New("unexpected Remove") }
			_, err := newFileWait(t.Context(), testWorkdir(t, p.Path), p, false, watcher)
			if !errors.Is(err, failure) || !strings.Contains(err.Error(), "wait.file directory") {
				t.Fatalf("Add: got %v, want %v", err, failure)
			}
		})
	}
}

func TestFileWaitErrorDuringAdd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := fileProbe(t)
		watcher := quietWatcher()
		watcher.errors = make(chan error)
		watcher.add = func(string) error {
			watcher.errors <- fsnotify.ErrEventOverflow
			return nil
		}
		_, err := newFileWait(t.Context(), testWorkdir(t, p.Path), p, false, watcher)
		if !errors.Is(err, fsnotify.ErrEventOverflow) {
			t.Fatalf("error during Add: %v", err)
		}
	})
}

func TestFileWaitCanceledDuringAdd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := fileProbe(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		watcher := quietWatcher()
		var adds int
		watcher.add = func(dir string) error {
			adds++
			cancel()
			return goneChild(dir)
		}
		_, err := newFileWait(ctx, testWorkdir(t, p.Path), p, false, watcher)
		synctest.Wait()
		if !errors.Is(err, context.Canceled) || adds != 1 {
			t.Fatalf("watch returned %v after %d calls to Add", err, adds)
		}
	})
}

func TestFileWaitGoneChildrenUntilDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := fileProbe(t)
		watcher := quietWatcher()
		start := time.Now()
		var lastAdd time.Duration
		watcher.add = func(dir string) error {
			lastAdd = time.Since(start)
			<-time.After(30 * time.Millisecond)
			return goneChild(dir)
		}
		_, err := newFileWait(t.Context(), testWorkdir(t, p.Path), p, false, watcher)
		elapsed := time.Since(start)
		// Let the Add still in flight at the deadline return.
		<-time.After(30 * time.Millisecond)
		synctest.Wait()
		if !errors.Is(err, context.DeadlineExceeded) || elapsed != p.Timeout || lastAdd >= p.Timeout {
			t.Fatalf("watch returned %v after %s, last Add at %s, want timeout after %s", err, elapsed, lastAdd, p.Timeout)
		}
	})
}
