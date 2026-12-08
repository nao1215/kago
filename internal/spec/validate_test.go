package spec

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/driver"
	"pgregory.net/rapid"
)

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
		names, err := MetricNames(again.Scenarios[0])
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

// TestStepLimits pins each step limit on both sides of its edge against the
// 320x240 client area of minimalSpec, which binds subject input only, and the
// default 10s settling timeout.
func TestStepLimits(t *testing.T) {
	nested := func(levels int) string {
		return strings.Repeat("repeat: {count: 1, steps: [{", levels) + "key: x" + strings.Repeat("}]}", levels)
	}
	for body, want := range map[string]string{
		"click: [319, 239]":      "",
		"click: [320, 0]":        "outside client area",
		"click: [0, 240]":        "outside client area",
		"click: [-1, 0]":         "must not be negative",
		"click: [0, -1]":         "must not be negative",
		"wheel: [319, 239, 500]": "",
		"wheel: [0, 0, 1000]":    "",
		"wheel: [0, 0, -1000]":   "",
		"wheel: [0, 0, 1001]":    "wheel notches exceed 1000",
		"wheel: [0, 0, -1001]":   "wheel notches exceed 1000",
		"wheel: [320, 0, 1]":     "outside client area",
		// An active window has a size of its own, which the driver checks.
		"click: [400, 100], window: active":          "",
		"wheel: [320, 0, 1], window: active":         "",
		"drag: [0, 0, 400, 300], window: active":     "",
		"click: [-1, 0], window: active":             "must not be negative",
		"key: x, button: right":                      "button and times require click",
		"key: x, times: 2":                           "button and times require click",
		"click: [1, 1], times: 1":                    "",
		"click: [1, 1], times: 2":                    "",
		"key: x, stable_for: 10s":                    "",
		"key: x, stable_for: 11s":                    "exceeds settling.timeout",
		"key: x, stable_for: 1s, after_input: false": "after_input: false turns off",
		"repeat: {count: 1, steps: [{key: x}]}":      "",
		"repeat: {count: 1000, steps: [{key: x}]}":   "",
		"repeat: {count: 0, steps: [{key: x}]}":      "must be in 1..1000",
		"repeat: {count: 1001, steps: [{key: x}]}":   "must be in 1..1000",
		nested(8): "",
		nested(9): "repeat requires depth <= 8",
		"repeat: {count: 1000, steps: [{repeat: {count: 100, steps: [{key: x}]}}]}":           "",
		"repeat: {count: 1000, steps: [{key: x}, {repeat: {count: 100, steps: [{key: x}]}}]}": "expanded steps",
		"wait: {stable_for: 1s, timeout: 1s}":                                                 "",
		"wait: {stable_for: 1s, masks: [[0, 0, 1, 1]]}":                                       "",
		"wait: {stable_for: 1s, masks: [[0, 0, 0, 1]]}":                                       "positive width,height",
		"wait: {stable_for: 1s, masks: [[0, 0, 1, 0]]}":                                       "positive width,height",
		"wait: {stable_for: 1s, masks: [[-1, 0, 1, 1]]}":                                      "nonnegative x,y",
		"wait: {stable_for: 1s, masks: [[0, -1, 1, 1]]}":                                      "nonnegative x,y",
		"wait: {stable_for: 1s, masks: [[0, 0, 1]]}":                                          "positive width,height",
	} {
		source := strings.Replace(minimalSpec, "shot: initial", "{"+body+"}", 1)
		_, err := Parse("limits.kago.yaml", []byte(source))
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", body, want, err)
		}
	}
}

// TestAppLimits checks that every app rule is reached after the earlier
// ones pass, and that a scenario's own settling is named in its error.
func TestAppLimits(t *testing.T) {
	for app, want := range map[string]string{
		"ready: {file: busy, stable_for: 5s}":                             "",
		"ready: {file: busy, stable_for: 6s}":                             "app.ready.stable_for exceeds app.ready.timeout",
		"fixtures: [{path: a, content: x}]":                               "",
		"fixtures: [{path: a, from: b}]":                                  "",
		"fixtures: [{path: a, content: x, from: b}]":                      "sets both content and from",
		"ready: {file: busy}, fixtures: [{path: a, content: x, from: b}]": "sets both content and from",
	} {
		source := strings.Replace(minimalSpec, "size: [320, 240]}", "size: [320, 240], "+app+"}", 1)
		_, err := Parse("app.kago.yaml", []byte(source))
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", app, want, err)
		}
	}
	source := strings.Replace(minimalSpec, "  - name: test\n", "  - name: test\n    settling: {stable_for: 2s, timeout: 1s}\n", 1)
	if _, err := Parse("settling.kago.yaml", []byte(source)); err == nil || !strings.Contains(err.Error(), "settling.kago.yaml:5: test: settling.stable_for exceeds settling.timeout") {
		t.Errorf("scenario settling: %v", err)
	}
	source = strings.Replace(minimalSpec, "  - name: test\n", "  - name: test\n    app: {ready: {file: busy, stable_for: 6s}}\n", 1)
	if _, err := Parse("app.kago.yaml", []byte(source)); err == nil || !strings.Contains(err.Error(), "app.kago.yaml:5: test: app.ready.stable_for exceeds") {
		t.Errorf("scenario app: %v", err)
	}
	source = strings.Replace(minimalSpec, "- shot: initial", "- {key: x, measure: op, stable_for: 1s}\n      - wait: {stable_for: 1s}", 1)
	if _, err := Parse("measure.kago.yaml", []byte(source)); err == nil || !strings.Contains(err.Error(), "stable_for on a measured input is unused") {
		t.Errorf("measured stable_for: %v", err)
	}
}
