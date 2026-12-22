package engine

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/spec"
)

// execOutput bounds the command output an exec failure quotes.
const execOutput = 2000

// exec runs an exec step's command in the scenario workdir and fails the step
// when it exits non-zero or outlives its timeout. The driver starts it with
// the application's environment, and the application keeps running meanwhile.
func (e *execution) exec(ctx context.Context, x spec.Exec) error {
	command, err := e.commandLine("exec.command", x.Command, x.Shell)
	if err != nil {
		return err
	}
	run, cancel := context.WithTimeout(ctx, x.Timeout.Or(spec.ExecTimeout))
	defer cancel()
	env := e.appEnv()
	maps.Copy(env, command.Env)
	output, err := e.device.Exec(run, driver.App{Command: command.Name, Args: command.Args, Env: env, Dir: e.work.dir, Verbatim: command.Verbatim})
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		// The run was interrupted; the command did not fail.
		return fmt.Errorf("exec %q: %w", x.Command, ctx.Err())
	}
	if run.Err() != nil {
		err = fmt.Errorf("did not finish within %s", x.Timeout.Or(spec.ExecTimeout))
	}
	err = shellMissing(err, x.Shell, command.Name)
	text := process.Tail(strings.TrimSpace(string(output)), execOutput)
	if text != "" {
		text = "\n" + text
	}
	return assertion{fmt.Sprintf("exec %q: %v%s", x.Command, err, text)}
}
