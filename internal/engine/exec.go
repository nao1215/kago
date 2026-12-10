package engine

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/spec"
)

// execOutput bounds the command output an exec failure quotes.
const execOutput = 2000

// exec runs an exec step's command in the scenario workdir with the
// application's environment and fails the step when it exits non-zero or
// outlives its timeout. The application keeps running meanwhile.
func (e *execution) exec(ctx context.Context, x spec.Exec) error {
	if err := e.vars.Guard("exec.command", x.Command, x.Shell); err != nil {
		return err
	}
	name, args, err := spec.CommandLine(e.expandField("command", x.Command), x.Shell)
	if err != nil {
		// The command as written: the expanded one can hold secret values.
		return fmt.Errorf("exec.command %q does not tokenize after expanding its references: %w", x.Command, err)
	}
	run, cancel := context.WithTimeout(ctx, x.Timeout.Or(spec.ExecTimeout))
	defer cancel()
	env := process.Environment(os.Environ(), e.appEnv())
	output, err := process.Run(run, e.work.dir, env, name, args...)
	if err == nil {
		return nil
	}
	if run.Err() != nil && ctx.Err() == nil {
		err = fmt.Errorf("did not finish within %s", x.Timeout.Or(spec.ExecTimeout))
	}
	err = shellMissing(err, x.Shell, name)
	text := process.Tail(strings.TrimSpace(string(output)), execOutput)
	if text != "" {
		text = "\n" + text
	}
	return assertion{fmt.Sprintf("exec %q: %v%s", x.Command, err, text)}
}

// shellMissing names the shell shell: true needs when it is not found, as on
// a system without one on the application's PATH.
func shellMissing(err error, shell bool, name string) error {
	if !shell || !process.NotFound(err) {
		return err
	}
	return fmt.Errorf("%w; shell: true runs the command with %s, so put a POSIX sh on the application's PATH", err, name)
}
