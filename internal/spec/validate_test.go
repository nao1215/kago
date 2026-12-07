package spec

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"pgregory.net/rapid"
)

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

func TestMeasurementVocabulary(t *testing.T) {
	for _, step := range []string{
		"repeat: {count: 0, steps: [{key: x}]}",
		"repeat: {count: 1001, steps: [{key: x}]}",
		"repeat: {count: 2, steps: []}",
		"repeat: {count: 2, steps: [{key: x}]}, window: active",
		"repeat: {count: 2, steps: [{key: x}]}, measure: bad",
		"shot: initial, measure: bad",
		"key: x, measure: ''",
		"key: x, measure: Upper",
		"key: x, measure: op, after_input: false",
		"key: x, measure: rss_end",
		"repeat: {count: 2, steps: [{key: x, measure: op}, {key: r, measure: op.rss}]}",
	} {
		source := strings.Replace(minimalSpec, "shot: initial", "{"+step+"}", 1)
		if _, err := Parse("bad.kago.yaml", []byte(source)); err == nil {
			t.Fatal("accepted", step)
		}
	}
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(2, 12).Draw(t, "count")
		suite, err := Parse("property.kago.yaml", []byte(minimalSpec))
		if err != nil {
			t.Fatal(err)
		}
		key := "x"
		suite.Scenarios[0].Name = "Mixed.Case-1"
		suite.Scenarios[0].Steps = []Step{{Repeat: &Repeat{Count: n, Steps: []Step{{Key: &key, Measure: "op"}}}}}
		suite.Scenarios[0].Assert = &Assert{RSSGrowth: &RSSGrowth{Measure: "op", AtMost: 1.5}}
		data, err := Format(suite)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse(suite.Path, data)
		if err != nil || !reflect.DeepEqual(suite, again) {
			t.Fatal(err, string(data))
		}
		names, err := metricNames(again.Scenarios[0])
		if err != nil || names[1] != "mixed.case-1.op" {
			t.Fatal(names, err)
		}
	})
}

func TestRepeatAndExpectationValidation(t *testing.T) {
	for _, body := range []string{
		"repeat: {count: 1000, steps: [{repeat: {count: 1000, steps: [{key: x}]}}]}",
		"repeat: {count: 2, steps: [{key: x, measure: op}, {key: r, measure: op}]}",
		"click: [1, 1], times: 0",
		"click: [1, 1], times: 3",
	} {
		source := strings.Replace(minimalSpec, "shot: initial", "{"+body+"}", 1)
		if _, err := Parse("bounds.kago.yaml", []byte(source)); err == nil {
			t.Fatal(body)
		}
	}
	suite, err := Parse("case.kago.yaml", []byte(minimalSpec))
	if err != nil {
		t.Fatal(err)
	}
	key := "x"
	disabled := false
	suite.Scenarios[0].Steps = []Step{{Repeat: &Repeat{Count: 2, Steps: []Step{{Key: &key, Measure: "op"}}}}}
	suite.Scenarios[0].Assert = &Assert{RSSGrowth: &RSSGrowth{Measure: "missing", AtMost: 1.5}}
	if err := suite.validate(); err == nil {
		t.Fatal("unrepeated measurement accepted")
	}
	for _, ratio := range []string{"0", ".inf"} {
		source := strings.Replace(minimalSpec, "  - name: test\n", "  - name: test\n    assert: {rss_growth: {measure: op, at_most: "+ratio+"}}\n", 1)
		source = strings.Replace(source, "shot: initial", "repeat: {count: 2, steps: [{key: x, measure: op}]}", 1)
		if _, err := Parse("growth.kago.yaml", []byte(source)); err == nil {
			t.Fatal(ratio, err)
		}
	}
	suite.Scenarios[0].Assert = nil
	suite.Scenarios[0].Settling = &Settling{AfterInput: &disabled}
	if err := suite.validate(); err == nil {
		t.Fatal("disabled scenario settling accepted")
	}
	suite.Scenarios[0].Steps[0].Repeat.Steps[0].AfterInput = new(true)
	if err := suite.validate(); err != nil {
		t.Fatal("step override rejected", err)
	}
}

func TestMeasurementWindowSelection(t *testing.T) {
	key := "x"
	for _, windows := range [][2]driver.Window{{"", "subject"}, {"active", "active"}, {"active", ""}, {"", "active"}} {
		steps := []Step{{Key: &key, Window: windows[0], Measure: "input"}, {Wait: &Wait{StableFor: dur("1ms")}, Window: windows[1]}}
		err := validateMeasurementWaits(steps, Settling{}.Settle())
		wantError := (windows[0] == "active") != (windows[1] == "active")
		if (err != nil) != wantError {
			t.Fatalf("windows %v: %v", windows, err)
		}
	}
}
