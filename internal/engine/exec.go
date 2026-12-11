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
	command, err := e.commandLine("exec.command", x.Command, x.Shell)
	if err != nil {
		return err
	}
	run, cancel := context.WithTimeout(ctx, x.Timeout.Or(spec.ExecTimeout))
	defer cancel()
	env := process.Environment(process.Environment(os.Environ(), e.appEnv()), command.Env)
	output, err := process.RunWith(run, e.work.dir, env, process.Options{Verbatim: command.Verbatim}, command.Name, command.Args...)
	if err == nil {
		return nil
	}
	if run.Err() != nil && ctx.Err() == nil {
		err = fmt.Errorf("did not finish within %s", x.Timeout.Or(spec.ExecTimeout))
	}
	err = shellMissing(err, x.Shell, command.Name)
	text := process.Tail(strings.TrimSpace(string(output)), execOutput)
	if text != "" {
		text = "\n" + text
	}
	return assertion{fmt.Sprintf("exec %q: %v%s", x.Command, err, text)}
}
