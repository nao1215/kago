//go:build unix

package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/spec"
)

// TestExecRunsInTheWorkdir checks that an exec step runs its command in the
// scenario workdir with the application's environment, so a later wait sees
// the file it wrote, and that a failing or slow command fails the step with
// its status and output.
func TestExecRunsInTheWorkdir(t *testing.T) {
	for _, test := range []struct {
		name string
		exec spec.Exec
		want string
	}{
		{"writes a file", spec.Exec{Command: `sh -c 'printf "$KAGO_MARK" > made.txt'`}, ""},
		{"fails", spec.Exec{Command: "echo broken >&2; exit 3", Shell: true}, "exit status 3\nbroken"},
		{"times out", spec.Exec{Command: "sleep 5", Timeout: dur("50ms")}, "did not finish within 50ms"},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := makeSpec(t)
			options.Update = true
			suite.App.Env = map[string]string{"KAGO_MARK": "${scenario}"}
			x := test.exec
			steps := []spec.Step{{Exec: &x}}
			if test.want == "" {
				steps = append(steps, spec.Step{Wait: &spec.Wait{File: "made.txt", Equals: new("test"), Timeout: dur("1s")}})
			}
			suite.Scenarios[0].Steps = append(steps, suite.Scenarios[0].Steps...)
			r := runFake(t, suite, options, newFake())
			if test.want == "" {
				if r.Error != "" {
					t.Fatal(r.Error)
				}
				return
			}
			if r.Execution || !strings.Contains(r.Error, test.want) {
				t.Fatalf("error %q (execution %t), want an assertion containing %q", r.Error, r.Execution, test.want)
			}
		})
	}
}

// TestShellMissing names the shell shell: true needs when it is not found,
// and leaves other failures and commands without a shell as they were.
func TestShellMissing(t *testing.T) {
	_, notFound := process.Run(context.Background(), t.TempDir(), nil, "kago-no-such-program")
	if !process.NotFound(notFound) {
		t.Fatalf("a missing program: %v", notFound)
	}
	if err := shellMissing(notFound, true, "sh"); !process.NotFound(err) || !strings.Contains(err.Error(), "set KAGO_SHELL to the absolute path of a shell") {
		t.Fatalf("shell not found: %v", err)
	}
	if err := shellMissing(notFound, false, "viewer"); !errors.Is(err, notFound) || strings.Contains(err.Error(), "KAGO_SHELL") {
		t.Fatalf("no shell: %v", err)
	}
	other := errors.New("exit status 2")
	if err := shellMissing(other, true, "sh"); !errors.Is(err, other) || strings.Contains(err.Error(), "KAGO_SHELL") {
		t.Fatalf("other failure: %v", err)
	}
}

// TestExecInterrupted reports a run canceled during an exec step as an
// execution error, not as a command that failed.
func TestExecInterrupted(t *testing.T) {
	suite, options := makeSpec(t)
	suite.Scenarios[0].Steps = []spec.Step{{Exec: &spec.Exec{Command: "touch ${specdir}/started; sleep 5", Shell: true}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		defer cancel()
		for range 500 {
			if _, err := os.Stat(filepath.Join(filepath.Dir(suite.Path), "started")); err == nil {
				return
			}
			<-time.After(10 * time.Millisecond)
		}
	}()
	r := Run(ctx, suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return newFake(), nil }, options)
	if !r.Execution || !strings.Contains(r.Error, "context canceled") {
		t.Fatalf("error %q (execution %t), want an interrupted execution", r.Error, r.Execution)
	}
}
