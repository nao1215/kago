package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// restart ends the application as the end of the scenario does and starts
// it again in the same workdir. The files of app.quit and app.idle that the
// first run left go first: the restarted application would read the quit
// file as a request to exit, and a stale idle file would hold before it
// started.
func (e *execution) restart(ctx context.Context) error {
	note, err := e.stop(ctx)
	if err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	if note != "" {
		e.recording.Note("restart", map[string]any{"forced_stop": note})
	}
	var files []string
	if e.app.Quit != nil {
		path, err := e.resolvePath("app.quit.file", "workdir_file", e.expandField("file", e.app.Quit.File))
		if err != nil {
			return err
		}
		files = append(files, path)
	}
	if e.idle != nil {
		idle, err := e.resolveProbe(*e.idle)
		if err != nil {
			return err
		}
		files = append(files, idle.Path)
	}
	for _, path := range files {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("restart: %w", err)
		}
	}
	return e.launch(ctx)
}
