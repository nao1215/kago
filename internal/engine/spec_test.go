package engine

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/diag"
	"pgregory.net/rapid"
)

const minimalSpec = `version: "1"
app: {command: app, size: [320, 240]}
scenarios:
  - name: test
    steps:
      - shot: initial
`

func TestStrictSpec(t *testing.T) {
	if _, err := Parse("valid.kago.yaml", []byte(minimalSpec)); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]string{
		"unknown":             strings.Replace(minimalSpec, "command:", "comand:", 1),
		"wrong command type":  strings.Replace(minimalSpec, "command: app", "command: [app]", 1),
		"numeric command":     strings.Replace(minimalSpec, "command: app", "command: 42", 1),
		"oversized frame":     strings.Replace(minimalSpec, "320, 240", "8192, 8192", 1),
		"wrong dimension":     strings.Replace(minimalSpec, "320, 240", "320, false", 1),
		"unknown nested shot": strings.Replace(minimalSpec, "shot: initial", "shot: {name: initial, surprise: true}", 1),
		"multiple actions":    strings.Replace(minimalSpec, "shot: initial", "shot: initial\n        key: x", 1),
		"invalid wait":        strings.Replace(minimalSpec, "shot: initial", "wait: -1s", 1),
		"invalid coordinate":  strings.Replace(minimalSpec, "shot: initial", "click: [320, 0]", 1),
		"invalid mask":        strings.Replace(minimalSpec, "shot: initial", "shot: {name: initial, masks: [[0, 0, -1, 2]]}", 1),
		"unsafe name":         strings.Replace(minimalSpec, "shot: initial", "shot: ../escape", 1),
		"invalid threshold":   strings.Replace(minimalSpec, "shot: initial", "shot: {name: initial, threshold: {percent: .nan}}", 1),
		"duplicate key":       strings.Replace(minimalSpec, "command: app", "command: app, command: bad", 1),
		"second document":     minimalSpec + "---\nunknown: key\n",
		"mods on a key":       strings.Replace(minimalSpec, "shot: initial", "key: a\n        mods: [ctrl]", 1),
		"mods on text":        strings.Replace(minimalSpec, "shot: initial", "type: a\n        mods: [shift]", 1),
		"unknown modifier":    strings.Replace(minimalSpec, "shot: initial", "click: [1, 1]\n        mods: [banana]", 1),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse("bad.kago.yaml", []byte(source))
			if err == nil {
				t.Fatal("invalid spec accepted")
			}
			if !strings.Contains(err.Error(), "bad.kago.yaml:") {
				t.Fatal("missing source location", err)
			}
		})
	}
}
func TestSpecProperties(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		name := rapid.StringMatching(`[a-z][a-z0-9]{0,20}`).Draw(t, "name")
		source := strings.Replace(minimalSpec, "shot: initial", "shot: "+name, 1)
		spec, err := Parse("generated.kago.yaml", []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		if spec.Scenarios[0].Steps[0].Shot.Name != name {
			t.Fatal("shot changed")
		}
	})
}
func FuzzParse(f *testing.F) {
	f.Add([]byte(minimalSpec))
	f.Add([]byte("version: [1]"))
	f.Fuzz(func(t *testing.T, data []byte) {
		spec, err := Parse("fuzz.kago.yaml", data)
		if err == nil && (spec == nil || len(spec.Scenarios) == 0) {
			t.Fatal("empty spec accepted")
		}
	})
}

func TestWaitChoiceLocation(t *testing.T) {
	source := strings.Replace(minimalSpec, "shot: initial", "wait: {delay: 1s, stable_for: 1s}", 1)
	_, err := Parse("choice.kago.yaml", []byte(source))
	if err == nil || !strings.Contains(err.Error(), "choice.kago.yaml:6:") {
		t.Fatalf("missing wait source line: %v", err)
	}
}

// dur parses a test duration literal.
func dur(text string) Duration {
	d, err := ParseDuration(text)
	if err != nil {
		panic(err)
	}
	return d
}

func TestCheckRun(t *testing.T) {
	parse := func(path, source string) *Spec {
		spec, err := Parse(path, []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		return spec
	}
	one := parse("one.kago.yaml", minimalSpec)
	measured := parse("measured.kago.yaml", strings.Replace(minimalSpec, "- shot: initial", "- {key: x, measure: op}", 1))
	if err := CheckRun([]*Spec{one}); err != nil {
		t.Fatal(err)
	}
	for want, specs := range map[string][]*Spec{
		"two.kago.yaml:1: scenario names must be unique across this run: test": {one, parse("two.kago.yaml", minimalSpec)},
		`other.kago.yaml:1: duplicate metric name "test.`:                      {measured, parse("other.kago.yaml", strings.Replace(strings.Replace(minimalSpec, "name: test", "name: Test", 1), "- shot: initial", "- {key: x, measure: op}", 1))},
	} {
		err := CheckRun(specs)
		if code, _ := diag.Of(err); code != diag.Spec || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q, got %v", want, err)
		}
	}
}

// TestWaitConditions pins which keys select a wait's condition and which qualify it.
func TestWaitConditions(t *testing.T) {
	for wait, want := range map[string]string{
		"{file: busy}": "",
		"{file: busy, equals: idle, stable_for: 1s}": "",
		"{stable_for: 1s, masks: [[0, 0, 1, 1]]}":    "",
		"{screen: initial, masks: [[0, 0, 1, 1]]}":   "",
		"{delay: 1s}":                               "",
		"{equals: idle}":                            "exactly one",
		"{stable_for: 1s, equals: idle}":            "wait.equals requires wait.file",
		"{file: busy, masks: [[0, 0, 1, 1]]}":       "wait.masks require",
		"{file: busy, screen: initial}":             "exactly one",
		"{delay: 1s, stable_for: 1s}":               "exactly one",
		"{delay: 1s, timeout: 2s}":                  "wait.delay takes no wait.timeout",
		"{file: busy, stable_for: 2s, timeout: 1s}": "wait.stable_for exceeds wait.timeout",
		"{stable_for: 2s, timeout: 1s}":             "wait.stable_for exceeds wait.timeout",
		"{file: busy, stable_for: 6s}":              "wait.stable_for exceeds wait.timeout",
		"{timeout: 1s}":                             "exactly one",
	} {
		source := strings.Replace(minimalSpec, "- shot: initial", "- shot: initial\n      - wait: "+wait, 1)
		_, err := Parse("wait.kago.yaml", []byte(source))
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", wait, want, err)
		}
	}
}

// TestScenarioOverridesKeyByKey writes each app and settling key alone in a
// scenario and requires every other key to keep the suite's value.
func TestScenarioOverridesKeyByKey(t *testing.T) {
	values := map[string]map[string][2]string{
		"App": {
			"window_title": {"a", "b"}, "timeout": {"1s", "2s"}, "command": {"a", "b"}, "shell": {"true", "false"},
			"env": {"{A: a}", "{B: b}"}, "cwd": {"x", "y"}, "size": {"[320, 240]", "[100, 100]"},
			"ready": {"{file: r}", "{file: s}"}, "quit": {"{file: q}", "{file: p}"}, "fixtures": {"[{path: a}]", "[{path: b}]"},
		},
		"Settling": {"masks": {"[[0, 0, 1, 1]]", "[]"}, "stable_for": {"1s", "2s"}, "timeout": {"10s", "20s"}, "after_input": {"true", "false"}},
	}
	block := func(scope string, override string, which int) string {
		var items []string
		for _, w := range scopeWords(scope) {
			v := values[scope][w.Key][0]
			if w.Key == override {
				v = values[scope][w.Key][which]
			}
			items = append(items, w.Key+": "+v)
		}
		return "{" + strings.Join(items, ", ") + "}"
	}
	for scope, key := range map[string]string{"App": "app", "Settling": "settling"} {
		for _, w := range scopeWords(scope) {
			pair, ok := values[scope][w.Key]
			if !ok {
				t.Fatalf("add suite and scenario values for %s.%s", key, w.Key)
			}
			document := func(suite, scenario string) string {
				out := "version: '1'\n" + key + ": " + suite + "\n"
				if key == "settling" {
					out += "app: {command: app, size: [320, 240]}\n"
				}
				return out + "scenarios: [{name: s, " + scenario + "steps: [{key: x}]}]\n"
			}
			source := document(block(scope, "", 0), key+": {"+w.Key+": "+pair[1]+"}, ")
			want := document(block(scope, w.Key, 1), "")
			got, err := Parse("override.kago.yaml", []byte(source))
			if err != nil {
				t.Fatal(w.Key, err)
			}
			expected, err := Parse("expected.kago.yaml", []byte(want))
			if err != nil {
				t.Fatal(w.Key, err)
			}
			r, e := got.resolve(got.Scenarios[0]), expected.resolve(expected.Scenarios[0])
			if !reflect.DeepEqual(r.app, e.app) || !reflect.DeepEqual(r.settling, e.settling) {
				t.Errorf("%s.%s: scenario override changed other keys\n got %+v %+v\nwant %+v %+v", key, w.Key, r.app, r.settling, e.app, e.settling)
			}
		}
	}
}

// TestCheckRunUnsetEnvironment fails a run before any scenario when a guarded
// field references an unset variable, and leaves shell commands to the shell.
func TestCheckRunUnsetEnvironment(t *testing.T) {
	for patch, want := range map[string]bool{
		"command: 'app ${env:KAGO_TEST_UNSET_RUN}'":              true,
		"command: app, cwd: '${env:KAGO_TEST_UNSET_RUN}'":        true,
		"command: 'app ${env:KAGO_TEST_UNSET_RUN}', shell: true": false,
		"command: 'app $${env:KAGO_TEST_UNSET_RUN}'":             false,
	} {
		spec, err := Parse("env.kago.yaml", []byte(strings.Replace(minimalSpec, "command: app", patch, 1)))
		if err != nil {
			t.Fatal(err)
		}
		err = CheckRun([]*Spec{spec})
		if code, _ := diag.Of(err); (code == diag.UnsetEnvironment) != want {
			t.Errorf("%s: %v", patch, err)
		}
	}
	spec, err := Parse("env.kago.yaml", []byte(strings.Replace(minimalSpec, "shot: initial", "type: '${env:KAGO_TEST_UNSET_RUN}'", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := diag.Of(CheckRun([]*Spec{spec})); code != diag.UnsetEnvironment {
		t.Fatal("type step with an unset variable accepted")
	}
}
