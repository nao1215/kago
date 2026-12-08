package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	for _, entry := range privateHome {
		if err := work.root.MkdirAll(entry.dir, 0700); err != nil {
			return fmt.Errorf("private %s: %w", entry.key, err)
		}
	}
	e.baselines, e.screens, e.artifacts = scenarioLayout(e.suite.Path, e.options.Artifacts, e.options.Platform, e.app.Size, e.scenario.Name)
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
		data, err = readRegular(nil, from, unbounded)
		if err != nil {
			return fmt.Errorf("fixture %q: copy from %q: %w", f.Path, f.From, err)
		}
	}
	if err := e.work.write(path, data); err != nil {
		return fmt.Errorf("fixture %q: %w", f.Path, err)
	}
	return nil
}

// privateHome lists the environment entries that point into the scenario
// workdir unless app.env sets them, and the directories kago creates for
// them, so the application neither reads nor changes the user's settings and
// parallel scenarios do not share state. The XDG directories take the places
// XDG gives them under HOME, so applications that ignore the variables agree.
var privateHome = []struct{ key, dir string }{
	{"HOME", "home"},
	{"XDG_CONFIG_HOME", "home/.config"},
	{"XDG_DATA_HOME", "home/.local/share"},
	{"XDG_CACHE_HOME", "home/.cache"},
	{"XDG_STATE_HOME", "home/.local/state"},
}

func (e *execution) launch(ctx context.Context) error {
	env := map[string]string{}
	for _, entry := range privateHome {
		env[entry.key] = filepath.Join(e.work.dir, entry.dir)
	}
	for k, v := range e.app.Env {
		env[k] = e.expandField("env", v)
	}
	if err := e.vars.Guard("app.command", e.app.Cmd(), e.app.RunsInShell()); err != nil {
		return err
	}
	if err := e.vars.Guard("app.cwd", e.app.Dir(), false); err != nil {
		return err
	}
	command, args, err := spec.CommandLine(e.expandField("command", e.app.Cmd()), e.app.RunsInShell())
	if err != nil {
		// The command as written: the expanded one can hold secret values.
		return fmt.Errorf("app.command %q does not tokenize after expanding its references: %w", e.app.Cmd(), err)
	}
	dir, err := e.resolvePath("app.cwd", "dir", e.expandField("cwd", e.app.Dir()))
	if err != nil {
		return err
	}
	app := driver.App{WindowTitle: e.app.Title(), Command: command, Args: args, Env: env, Dir: dir}
	if err := e.device.Launch(ctx, app); err != nil {
		return err
	}
	if e.ready != nil {
		ready, err := e.resolveProbe(*e.ready)
		if err != nil {
			return err
		}
		if _, err := waitFile(ctx, e.work, ready); err != nil {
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

// remove closes the root and deletes the directory with its contents.
func (w *workdir) remove() error {
	return errors.Join(w.root.Close(), os.RemoveAll(w.dir))
}

// read reads the regular file at path as readRegular does.
func (w *workdir) read(path string, limit int64) ([]byte, error) {
	name, err := w.name(path)
	if err != nil {
		return nil, err
	}
	data, err := readRegular(w.root, name, limit)
	return data, escaped(path, err)
}

// modTime returns the modification time of the file at path.
func (w *workdir) modTime(path string) (time.Time, error) {
	name, err := w.name(path)
	if err != nil {
		return time.Time{}, err
	}
	info, err := w.root.Stat(name)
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

// maxLinks bounds the symbolic links target follows, as the kernel's limit does.
const maxLinks = 40

// target returns the file path leads to through the relative symbolic links
// of its last element that stay in the work directory, read through root;
// path itself when it is no such link.
func (w *workdir) target(path string) string {
	current := path
	for range maxLinks {
		name, err := w.name(current)
		if err != nil {
			return path
		}
		link, err := w.root.Readlink(name)
		if err != nil {
			break
		}
		if filepath.IsAbs(link) {
			return path
		}
		current = filepath.Join(filepath.Dir(current), link)
	}
	if _, err := w.name(current); err != nil {
		return path
	}
	return current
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
