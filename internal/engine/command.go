package engine

import (
	"fmt"

	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/spec"
)

// commandLine resolves the command a spec key holds, app.command or
// exec.command, the one way both start it: the references are guarded,
// expanded and the result resolved, through the shell when shell is set.
// Errors name the command as written: the expanded one can hold secret
// values.
func (e *execution) commandLine(key, command string, shell bool) (spec.Command, error) {
	if err := e.vars.Guard(key, command, shell); err != nil {
		return spec.Command{}, err
	}
	resolved, err := spec.CommandLine(e.expandField("command", command), shell)
	if err != nil {
		return spec.Command{}, fmt.Errorf("%s %q does not tokenize after expanding its references: %w", key, command, err)
	}
	return resolved, nil
}

// shellMissing names the shell shell: true needs when it is not found, and
// how to choose another.
func shellMissing(err error, shell bool, name string) error {
	if !shell || !process.NotFound(err) {
		return err
	}
	return fmt.Errorf("%w; shell: true runs the command with %s; set %s to the absolute path of a shell", err, name, spec.ShellVariable)
}
