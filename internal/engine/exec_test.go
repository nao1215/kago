//go:build unix

package engine

import (
	"strings"
	"testing"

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
