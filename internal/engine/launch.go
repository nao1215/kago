package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/spec"
)

func (e *execution) prepare() error {
	work, err := openWorkdir()
	if err != nil {
		return err
	}
	e.work = work
	e.vars = spec.NewVariables(work.dir, e.suite.Path, e.scenario.Name)
	for _, entry := range spec.PrivateHome {
		if err := work.root.MkdirAll(entry.Dir, 0700); err != nil {
			return fmt.Errorf("private %s: %w", entry.Key, err)
		}
	}
	for _, f := range e.app.Fixtures {
		if err := e.fixture(f); err != nil {
			return err
		}
	}
	return nil
}

// fixture writes one fixture into the workdir as atago's fixture step does:
// the path is confined to the workdir and from is read beside the spec.
func (e *execution) fixture(f spec.Fixture) error {
	path, err := e.resolvePath("fixtures[].path", "workdir_file", e.expandField("path", f.Path))
	if err != nil {
		return err
	}
	data := []byte(e.expandField("content", f.Content))
	if f.From != "" {
		from, err := e.resolvePath("fixtures[].from", "spec_file", e.expandField("from", f.From))
		if err != nil {
			return err
		}
		data, err = readRegular(from, unbounded)
		if err != nil {
			return fmt.Errorf("fixture %q: copy from %q: %w", f.Path, f.From, err)
		}
	}
	if err := e.work.write(path, data); err != nil {
		return fmt.Errorf("fixture %q: %w", f.Path, err)
	}
	return nil
}

// appEnv is the environment the application starts with over kago's own:
// the private HOME and XDG directories, then app.env.
func (e *execution) appEnv() map[string]string {
	env := spec.PrivateHomeEnv(e.work.dir)
	for k, v := range e.app.Env {
		env[k] = e.expandField("env", v)
	}
	return env
}

func (e *execution) launch(ctx context.Context) error {
	env := e.appEnv()
	command, err := e.commandLine("app.command", e.app.Cmd(), e.app.RunsInShell())
	if err != nil {
		return err
	}
	if err := e.vars.Guard("app.cwd", e.app.Dir(), false); err != nil {
		return err
	}
	dir, err := e.resolvePath("app.cwd", "dir", e.expandField("cwd", e.app.Dir()))
	if err != nil {
		return err
	}
	maps.Copy(env, command.Env)
	app := driver.App{WindowTitle: e.app.Title(), Command: command.Name, Args: command.Args, Env: env, Dir: dir, Verbatim: command.Verbatim}
	if err := e.device.Launch(ctx, app); err != nil {
		return shellMissing(err, e.app.RunsInShell(), command.Name)
	}
	if e.idle != nil {
		idle, err := e.resolveProbe(*e.idle)
		if err != nil {
			return err
		}
		if _, err := waitFile(ctx, e.work, idle); err != nil {
			return err
		}
	}
	// A first checkpoint that declares a blank start screen accepts a blank frame as settled.
	if first := firstShot(e.scenario.Steps); first == nil || !first.AllowBlank {
		if err := e.awaitPaint(ctx); err != nil {
			return err
		}
	}
	return e.stable(ctx, e.settling)
}

// stop ends the application before the driver closes. With app.quit it
// creates the quit file and waits for the exit; a timeout fails the scenario.
// Without it the driver asks the application to close its windows and names
// its request and grace in the exit. Either
// way an application that does not exit is signaled, and the note says so.
// A launched process that exits on its own with a nonzero status, or that a
// signal kago did not send ends, fails the scenario, also when kago then had
// to signal processes it left. A driver that cannot
// stop the application leaves it to Close, which fails a scenario with
// app.quit: its quit file would go unanswered and its exit unchecked.
func (e *execution) stop(ctx context.Context) (string, error) {
	var grace time.Duration
	var request string
	quit := e.app.Quit
	if quit != nil {
		path, err := e.resolvePath("app.quit.file", "workdir_file", e.expandField("file", quit.File))
		if err != nil {
			return "", err
		}
		if err := e.work.write(path, nil); err != nil {
			return "", fmt.Errorf("app.quit.file: %w", err)
		}
		grace, request = quit.Deadline(), "kago created the quit file "+path
	}
	exit, err := e.device.Stop(ctx, grace)
	if errors.Is(err, errors.ErrUnsupported) {
		if quit != nil {
			return "", fmt.Errorf("app.quit: the driver cannot wait for the application to exit: %w", err)
		}
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if quit == nil {
		grace, request = exit.Grace, exit.Request
	}
	failure := exitFailure(exit, request, quit != nil)
	if exit.Signal == "" {
		return "", failure
	}
	note := fmt.Sprintf("the application did not exit within %s after %s; kago sent %s", grace, request, exit.Signal)
	if exit.Unrequested {
		note = fmt.Sprintf("no application window accepts %s; kago sent %s", request, exit.Signal)
	}
	if failure != nil {
		return note, failure
	}
	if quit != nil {
		return note, fmt.Errorf("quit: %s", note)
	}
	return note, nil
}

// exitFailure fails an application that ended on its own after request with
// a nonzero status or by a signal; nil for a clean exit.
func exitFailure(exit driver.Exit, request string, quit bool) error {
	var how string
	switch {
	case exit.Crash != "":
		how = "was killed by " + exit.Crash
	case exit.Code != 0:
		how = fmt.Sprintf("exited with status %d", exit.Code)
	default:
		return nil
	}
	message := fmt.Sprintf("the application %s after %s", how, request)
	if quit {
		message = "quit: " + message
	}
	return assertion{message}
}

// firstShot returns the first checkpoint the steps reach, looking inside repeats.
func firstShot(steps []spec.Step) *spec.Shot {
	for _, step := range spec.ExpandRepeats(steps) {
		if step.Shot != nil {
			return step.Shot
		}
	}
	return nil
}

// expandField expands the references in the value of the expanding key. It
// is the engine's only expansion, so Word.Expands says exactly which values expand.
func (e *execution) expandField(key, value string) string {
	_ = key // K030 matches the literal keys of every call against Word.Expands.
	return e.vars.Expand(value)
}

// resolvePath resolves an expanded path field with its kind's resolver.
func (e *execution) resolvePath(field, kind, path string) (string, error) {
	resolved, err := e.vars.Path(kind, path)
	if err != nil {
		return "", fmt.Errorf("%s %w", field, err)
	}
	return resolved, nil
}

// workdir is the scenario work directory. kago reads and writes every file in
// it through root, so a symbolic link the application creates there cannot
// lead a read or write outside it, even when it appears after the path was
// confined. Paths are those confine resolved: absolute and lexically inside dir.
type workdir struct {
	dir  string
	root *os.Root
}

// openWorkdir creates a private scenario work directory and opens it as a root.
func openWorkdir() (*workdir, error) {
	dir, err := os.MkdirTemp("", "kago-scenario-")
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	return &workdir{dir: dir, root: root}, nil
}

// removeRetry bounds how long remove retries deleting the work directory.
// On Windows a file stays locked for a moment after the process that held it
// ended: Qt Designer's files failed to delete with a sharing violation right
// after the application stopped (crossplatform.yml run 49177344153).
const removeRetry = 3 * time.Second

// removeInterval is the pause between those tries.
const removeInterval = 100 * time.Millisecond

// remove closes the root and deletes the directory with its contents,
// trying again for up to removeRetry while a file in it is still in use.
func (w *workdir) remove() error {
	closed := w.root.Close()
	ctx, cancel := context.WithTimeout(context.Background(), removeRetry)
	defer cancel()
	var last error
	err := driver.Poll(ctx, removeInterval, func() (bool, error) {
		last = os.RemoveAll(w.dir)
		return last == nil, nil
	}, func(error) error { return last })
	return errors.Join(closed, err)
}

// readProbe reads the regular file at path for a file probe without
// following a symbolic link there. When no regular file is there it returns
// why instead and no error: the path is missing, holds another kind of entry
// (a symbolic link, a directory, a FIFO), which is neither followed nor
// opened, or was replaced between the check and the open. The probe then
// does not hold and its wait goes on.
func (w *workdir) readProbe(path string, limit int64) (data []byte, absent string, err error) {
	name, err := w.name(path)
	if err != nil {
		return nil, "", err
	}
	info, err := w.root.Lstat(name)
	if os.IsNotExist(err) {
		return nil, "missing", nil
	}
	if err != nil {
		return nil, "", escaped(path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, kind(info.Mode()) + ", not a regular file", nil
	}
	file, err := openRegular(w.root, name)
	if os.IsNotExist(err) || errors.Is(err, errNotRegular) {
		return nil, "replaced while read", nil
	}
	if err != nil {
		return nil, "", escaped(path, err)
	}
	opened, err := file.Stat()
	if err == nil && !os.SameFile(info, opened) {
		return nil, "replaced while read", file.Close()
	}
	if err != nil {
		return nil, "", errors.Join(err, file.Close())
	}
	data, err = readLimited(file, path, limit)
	return data, "", err
}

// modTime returns the modification time of the entry at path, not following
// a symbolic link there.
func (w *workdir) modTime(path string) (time.Time, error) {
	name, err := w.name(path)
	if err != nil {
		return time.Time{}, err
	}
	info, err := w.root.Lstat(name)
	if err != nil {
		return time.Time{}, escaped(path, err)
	}
	return info.ModTime(), nil
}

// write atomically replaces the file at path with data, creating its parents.
func (w *workdir) write(path string, data []byte) error {
	name, err := w.name(path)
	if err != nil {
		return err
	}
	return escaped(path, writeIn(w.root, name, func(out io.Writer) error {
		_, err := out.Write(data)
		return err
	}))
}

// name returns path relative to the work directory.
func (w *workdir) name(path string) (string, error) {
	name, err := filepath.Rel(w.dir, path)
	if err != nil || !filepath.IsLocal(name) {
		return "", fmt.Errorf("%q escapes the scenario workdir", path)
	}
	return name, nil
}

// escaped names a symbolic link that leads outside the work directory in
// err, which os.Root reports without an exported error value.
func escaped(path string, err error) error {
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if cause.Error() == "path escapes from parent" {
			return fmt.Errorf("%s escapes the scenario workdir through a symbolic link; kago follows only relative links that stay inside it", path)
		}
	}
	return err
}
