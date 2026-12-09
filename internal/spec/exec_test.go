package spec

import (
	"strings"
	"testing"
)

func TestExecForms(t *testing.T) {
	head := "version: '1'\napp: {command: x, size: [10, 10]}\nscenarios:\n  - name: a\n    steps:\n"
	spec, err := Parse("a.kago.yaml", []byte(head+"      - exec: rm a.txt\n      - exec: {command: 'chmod 000 ${workdir}/b', shell: true, timeout: 2s}\n"))
	if err != nil {
		t.Fatal(err)
	}
	short, full := spec.Scenarios[0].Steps[0].Exec, spec.Scenarios[0].Steps[1].Exec
	if short == nil || short.Command != "rm a.txt" || short.Shell || short.Timeout.Or(ExecTimeout) != ExecTimeout {
		t.Fatalf("short form %+v", short)
	}
	if full == nil || !full.Shell || full.Timeout.Or(ExecTimeout).String() != "2s" {
		t.Fatalf("object form %+v", full)
	}
	for step, want := range map[string]string{
		"      - exec: {shell: true}":             "command is required",
		"      - exec: 'rm ${missing}'":           "missing",
		"      - exec: 'a | b'":                   "shell",
		"      - {exec: rm a, key: x}":            "found key and exec",
		"      - exec: {command: rm, tmeout: 1s}": `did you mean "timeout"?`,
	} {
		if _, err := Parse("a.kago.yaml", []byte(head+step+"\n")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", strings.TrimSpace(step), err, want)
		}
	}
}
