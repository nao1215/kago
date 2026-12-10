package spec

import (
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// TestCommandLineMatchesAtago pins the argv atago's run.command produces on
// POSIX for the same text: go-shellwords quoting, C-style backslash escapes,
// and the shell path for shell: true.
func TestCommandLineMatchesAtago(t *testing.T) {
	for command, want := range map[string][]string{
		"app":                             {"app"},
		"echo a b c":                      {"echo", "a", "b", "c"},
		`app --title "a b"`:               {"app", "--title", "a b"},
		`app '{"k":"v"}'`:                 {"app", `{"k":"v"}`},
		`app "it's"`:                      {"app", "it's"},
		`app 'say "hi"'`:                  {"app", `say "hi"`},
		`app "a\"b"`:                      {"app", `a"b`},
		`app a\ b`:                        {"app", "a b"},
		`app a\tb`:                        {"app", "a\tb"},
		"app\targ\nnext\r\n":              {"app", "arg", "next"},
		"  /usr/bin/python3  x.py  -- y ": {"/usr/bin/python3", "x.py", "--", "y"},
		`app ""`:                          {"app", ""},
		"app --dir=/tmp/a$b":              {"app", "--dir=/tmp/a$b"},
	} {
		name, args, err := CommandLine(command, false)
		if err != nil {
			t.Fatalf("%q: %v", command, err)
		}
		if got := append([]string{name}, args...); !reflect.DeepEqual(got, want) {
			t.Errorf("%q tokenized to %q, want %q", command, got, want)
		}
	}
	for _, command := range []string{"", "   ", `app "unclosed`, `app 'unclosed`} {
		if _, _, err := CommandLine(command, false); err == nil {
			t.Errorf("%q accepted", command)
		}
	}
	name, args, err := CommandLine("echo hi | wc -l", true)
	if err != nil || name != shellPath || !reflect.DeepEqual(args, []string{"-c", "echo hi | wc -l"}) {
		t.Fatalf("shell command line: %s %q %v", name, args, err)
	}
	// Windows has no /bin/sh; rosier's shell: true specs failed there to
	// start /bin/sh until it took the sh on the PATH.
	for goos, want := range map[string]string{"linux": "/bin/sh", "darwin": "/bin/sh", "windows": "sh"} {
		if got := shellFor(goos); got != want {
			t.Errorf("shellFor(%q) = %q, want %q", goos, got, want)
		}
	}
}

// TestShellMetacharMatchesAtago uses atago's guarded and allowed commands.
func TestShellMetacharMatchesAtago(t *testing.T) {
	for command, want := range map[string]string{
		"echo hi > out.txt":  ">",
		"echo hi >> out.txt": ">>",
		"cat < in.txt":       "<",
		"echo hi | wc -l":    "|",
		"a || b":             "||",
		"a && b":             "&&",
		"echo hi; echo bye":  ";",
		"echo $(date)":       "$(",
		"echo `date`":        "`",
		"grep '>>' in.txt":   "",
		`grep ">" in.txt`:    "",
		`echo \> x`:          "",
		"sleep 1 &":          "",
		"echo ${workdir}":    "",
	} {
		if got := shellMetachar(command); got != want {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
	if err := checkCommand("echo hi > out", false); err == nil || !strings.Contains(err.Error(), "shell: true") {
		t.Fatal(err)
	}
	if err := checkCommand("echo hi > out", true); err != nil {
		t.Fatal(err)
	}
}

func TestVariableExpansion(t *testing.T) {
	t.Setenv("KAGO_TEST_SET", "value")
	t.Setenv("KAGO_TEST_EMPTY", "")
	v := Variables{builtinWorkdir: "/w", builtinSpecdir: "/s", builtinScenario: "case"}
	for in, want := range map[string]string{
		"${workdir}/a":              "/w/a",
		"${specdir}:${scenario}":    "/s:case",
		"${env:KAGO_TEST_SET}":      "value",
		"[${env:KAGO_TEST_EMPTY}]":  "[]",
		"$${workdir}":               "${workdir}",
		"$$${workdir}":              "$${workdir}",
		"${env:KAGO_TEST_UNSET_X}":  "${env:KAGO_TEST_UNSET_X}",
		"${unknown}":                "${unknown}",
		"$HOME ${1} ${} $$ {{x}}":   "$HOME ${1} ${} $$ {{x}}",
		"${workdir}${workdir}":      "/w/w",
		"pid $$ and ${scenario}.go": "pid $$ and case.go",
	} {
		if got := v.Expand(in); got != want {
			t.Errorf("expand(%q) = %q, want %q", in, got, want)
		}
	}
	if got := v.unresolved("${workdir} $${nope} ${nope} ${env:KAGO_TEST_UNSET_X}"); !reflect.DeepEqual(got, []string{"nope", "env:KAGO_TEST_UNSET_X"}) {
		t.Fatal(got)
	}
}

func TestVariableGuard(t *testing.T) {
	t.Setenv("KAGO_TEST_LEAK", "${workdir}")
	v := Variables{builtinWorkdir: "/w"}
	for _, test := range []struct {
		text  string
		shell bool
		want  string
	}{
		{text: "app ${workdir}"},
		{text: "app ${env:KAGO_TEST_UNSET_X}", shell: true, want: "is not set"},
		{text: "app ${HOME}", shell: true},
		{text: "app $${nope}"},
		{text: "app ${env:KAGO_TEST_LEAK}", want: "single-pass"},
		{text: "app ${env:KAGO_TEST_LEAK}", shell: true},
	} {
		err := v.Guard("app.command", test.text, test.shell)
		if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%q shell=%t: %v", test.text, test.shell, err)
		}
	}
}

// TestUnknownVariablesRejectedWhileParsing covers the guarded fields: a name
// nothing defines fails at load, an env: name waits for the run.
func TestUnknownVariablesRejectedWhileParsing(t *testing.T) {
	for patch, ok := range map[string]bool{
		"command: 'app ${workdir}'":           true,
		"command: 'app ${env:ANY}'":           true,
		"command: 'app ${work}'":              false,
		"command: 'app ${work}', shell: true": true,
		"command: app, cwd: '${nope}'":        false,
		"command: app, cwd: '$${nope}'":       true,
	} {
		source := strings.Replace(minimalSpec, "command: app", patch, 1)
		if _, err := Parse("vars.kago.yaml", []byte(source)); (err == nil) != ok {
			t.Errorf("%s: %v", patch, err)
		}
	}
	for _, step := range []string{"type: '${nope}'", "wait: {file: '${nope}'}", "wait: {file: f, equals: '${nope}'}"} {
		source := strings.Replace(minimalSpec, "shot: initial", step, 1)
		if _, err := Parse("vars.kago.yaml", []byte(source)); err == nil || !strings.Contains(err.Error(), "${nope}") {
			t.Errorf("%s: %v", step, err)
		}
	}
	// Every expanding field rejects an unknown name, on the line of its value.
	for _, patch := range []string{
		"command: app, env: {A: '${nope}'}",
		"command: app, fixtures: [{path: '${nope}'}]",
		"command: app, fixtures: [{path: a, content: '${nope}'}]",
		"command: app, fixtures: [{path: a, from: '${nope}'}]",
		"command: app, idle: {file: '${nope}'}",
		"command: app, idle: {file: r, equals: '${nope}'}",
		"command: app, quit: {file: '${nope}'}",
	} {
		source := strings.Replace(minimalSpec, "command: app", patch, 1)
		_, err := Parse("vars.kago.yaml", []byte(source))
		if err == nil || !strings.Contains(err.Error(), "vars.kago.yaml:2:") || !strings.Contains(err.Error(), "${nope}") {
			t.Errorf("%s: %v", patch, err)
		}
	}
	source := strings.Replace(minimalSpec, "command: app", "command: app, env: {A: '${env:HOME}${workdir}$${nope}'}", 1)
	if _, err := Parse("vars.kago.yaml", []byte(source)); err != nil {
		t.Fatal(err)
	}
}

// TestCommandReferencesFollowResolvedShell checks app.command against the
// scenario's effective shell setting: an inherited shell: true leaves ${NAME}
// to the shell, and a scenario's shell: false rejects the suite command's
// unknown name on the line of that command.
func TestCommandReferencesFollowResolvedShell(t *testing.T) {
	inherited := `version: "1"
app: {command: app, size: [320, 240], shell: true, env: {TITLE: t}}
scenarios:
  - name: test
    app:
      command: exec gui --title "${TITLE}"
    steps:
      - shot: initial
`
	if _, err := Parse("vars.kago.yaml", []byte(inherited)); err != nil {
		t.Fatalf("inherited shell: %v", err)
	}
	turnedOff := `version: "1"
app:
  size: [320, 240]
  shell: true
  command: exec gui --title "${TITLE}"
scenarios:
  - name: test
    app: {shell: false}
    steps:
      - shot: initial
`
	_, err := Parse("vars.kago.yaml", []byte(turnedOff))
	if err == nil || !strings.Contains(err.Error(), "vars.kago.yaml:5:") || !strings.Contains(err.Error(), "${TITLE}") {
		t.Fatalf("scenario shell: false: %v", err)
	}
}

func TestWorkdirPaths(t *testing.T) {
	for path, want := range map[string]string{"a": "/w/a", "/w/b/../c": "/w/c", "/w": "/w", "": "/w", "/other": "", "/w/../x": "", "../x": "", "a/../../b": ""} {
		got, err := confine("/w", path)
		if want == "" && err == nil || want != "" && got != want {
			t.Errorf("confine(%q) = %q, %v", path, got, err)
		}
	}
	for cwd, want := range map[string]string{"": "/w", ".": "/w", "sub": "/w/sub", "/abs": "/abs", "../x": ""} {
		got, err := resolvers["dir"]("/w", cwd)
		if want == "" && err == nil || want != "" && got != want {
			t.Errorf("dir %q = %q, %v", cwd, got, err)
		}
	}
	// Parsing accepts a workdir file only where running can confine it.
	for path, ok := range map[string]bool{"a": true, ".": true, "${workdir}/a": true, "${scenario}.txt": true, "/abs": false, "../a": false, "a/../../b": false, "${workdir}/../a": false, "$${workdir}/a": true} {
		if err := checkPath("workdir_file")(reflect.ValueOf(path)); (err == nil) != ok {
			t.Errorf("workdir_file %q: %v", path, err)
		}
	}
	for path, ok := range map[string]bool{"sub": true, "/abs": true, "${workdir}": true, "../a": false, "${env:DEMO}": true, "${env:DEMO}/demo": true} {
		if err := checkPath("dir")(reflect.ValueOf(path)); (err == nil) != ok {
			t.Errorf("dir %q: %v", path, err)
		}
	}
	// Parsing resolves no reference text: Windows rejects the colon of
	// ${env:NAME} in a path, and a cwd of ${env:DEMO} failed there.
	for path, want := range map[string]string{
		"${env:DEMO}/demo":  placeholderReference + "/demo",
		"${workdir}/a":      placeholderWorkdir + "/a",
		"${scenario}.txt":   placeholderReference + ".txt",
		"$${env:DEMO}/demo": "$${env:DEMO}/demo",
	} {
		if got := parsingPath(path); got != want {
			t.Errorf("parsingPath(%q) = %q, want %q", path, got, want)
		}
	}
}

// TestExpansionProperties checks that escaping every reference makes expansion
// the identity, as atago's Escape guarantees.
func TestExpansionProperties(t *testing.T) {
	v := Variables{builtinWorkdir: "/w", builtinSpecdir: "/s", builtinScenario: "c"}
	rapid.Check(t, func(t *rapid.T) {
		text := rapid.StringMatching(`([a-z $/{}]|\$\{(workdir|specdir|scenario|nope)\})*`).Draw(t, "text")
		escaped := varRef.ReplaceAllStringFunc(text, func(m string) string { return "$" + m })
		if got := v.Expand(escaped); got != text {
			t.Fatalf("expand(escape(%q)) = %q", text, got)
		}
	})
}
