package spec

import (
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// TestWaitConditions pins which keys select a wait's condition and which
// qualify it: stable_for qualifies every condition but delay and selects none.
func TestWaitConditions(t *testing.T) {
	for _, test := range [][2]string{
		{"{file: busy}", ""},
		{"{file: busy, equals: idle, stable_for: 1s}", ""},
		{"{file: busy, equals: ''}", ""},
		{"{pixels: unchanged}", ""},
		{"{pixels: unchanged, stable_for: 1s, masks: [[0, 0, 1, 1]]}", ""},
		{"{screen: initial}", ""},
		{"{screen: initial, stable_for: 1s, timeout: 2s}", ""},
		{"{delay: 1s}", ""},
		{"{stable_for: 1s, masks: [[0, 0, 1, 1]]}", "write pixels: unchanged beside it"},
		{"{pixels: changed}", "expected unchanged"},
		{"{screen: initial, masks: [[0, 0, 1, 1]]}", "compares with the masks of shot initial"},
		{"{screen: other}", "wait.screen other names no shot of this scenario"},
		{"{equals: idle}", "exactly one"},
		{"{pixels: unchanged, equals: idle}", "wait.equals requires wait.file"},
		{"{file: busy, masks: [[0, 0, 1, 1]]}", "wait.masks require wait.pixels"},
		{"{file: busy, screen: initial}", "exactly one"},
		{"{pixels: unchanged, screen: initial}", "exactly one"},
		{"{delay: 1s, stable_for: 1s}", "wait.delay takes no timeout or stable_for"},
		{"{delay: 1s, timeout: 2s}", "wait.delay takes no timeout or stable_for"},
		{"{file: busy, stable_for: 2s, timeout: 1s}", "wait.stable_for exceeds wait.timeout"},
		{"{pixels: unchanged, stable_for: 2s, timeout: 1s}", "wait.stable_for exceeds wait.timeout"},
		{"{screen: initial, stable_for: 11s}", "wait.stable_for exceeds wait.timeout"},
		{"{file: busy, stable_for: 6s}", "wait.stable_for exceeds wait.timeout"},
		{"{timeout: 1s}", "exactly one"},
	} {
		wait, want := test[0], test[1]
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
		"repeat: {count: 2, steps: [{key: x}]}, record: bad",
		"shot: initial, record: bad",
		"key: x, record: ''",
		"key: x, record: 'a b'",
		"key: x, record: {name: op, until: {delay: 1s}}",
		"key: x, record: {name: op, until: {pixels: unchanged}}, after_input: true",
		"key: x, record: op, after_input: false",
		"key: x, record: rss_end",
		"repeat: {count: 2, steps: [{key: x, record: op}, {key: r, record: op.rss}]}",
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
		suite.Scenarios[0].Steps = []Step{{Repeat: &Repeat{Count: n, Steps: []Step{{Key: &key, Record: &Record{Name: "op"}}}}}}
		suite.Scenarios[0].Assert = &Assert{RSSGrowth: &RSSGrowth{Record: &Record{Name: "op"}, Lte: 1.5}}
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
		"repeat: {count: 2, steps: [{key: x, record: op}, {key: r, record: op}]}",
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
	suite.Scenarios[0].Steps = []Step{{Repeat: &Repeat{Count: 2, Steps: []Step{{Key: &key, Record: &Record{Name: "op"}}}}}}
	suite.Scenarios[0].Assert = &Assert{RSSGrowth: &RSSGrowth{Record: &Record{Name: "missing"}, Lte: 1.5}}
	if err := suite.validate(); err == nil {
		t.Fatal("unrepeated measurement accepted")
	}
	for _, ratio := range []string{"0", ".inf"} {
		source := strings.Replace(minimalSpec, "  - name: test\n", "  - name: test\n    assert: {rss_growth: {record: op, lte: "+ratio+"}}\n", 1)
		source = strings.Replace(source, "shot: initial", "repeat: {count: 2, steps: [{key: x, record: op}]}", 1)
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
		"click: [0, 240]":        "outside client area: y 240 is not below app.size [320, 240]",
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
		"burst: [{key: down}, {type: ab}, {click: [319, 239], button: right, times: 2}]":      "",
		"burst: [{drag: [0, 0, 10, 10], mods: [ctrl]}, {wheel: [1, 1, -3]}, {move: [1, 1]}]":  "",
		"burst: []":                                                         "must not be empty",
		"burst: [{click: [320, 0]}]":                                        "outside client area",
		"burst: [{key: x, click: [1, 1]}]":                                  "exactly one action",
		"burst: [{shot: x}]":                                                `unknown key "shot" in Burst`,
		"burst: [{wait: {delay: 1s}}]":                                      `unknown key "wait" in Burst`,
		"burst: [{burst: [{key: x}]}]":                                      `unknown key "burst" in Burst`,
		"burst: [{key: x, record: r}]":                                      `unknown key "record" in Burst`,
		"burst: [{key: x, window: active}]":                                 `unknown key "window" in Burst`,
		"burst: [{key: x}], window: active":                                 "burst takes no window",
		"burst: [{key: x}], stable_for: 1s":                                 "burst takes no stable_for",
		"burst: [{key: x}], after_input: false":                             "burst takes no after_input",
		"burst: [{key: x}], record: r":                                      "burst takes no record",
		"burst: [{key: x}], key: y":                                         "exactly one action",
		"repeat: {count: 2, steps: [{burst: [{key: x}, {key: y}]}]}":        "",
		"wait: {pixels: unchanged, stable_for: 1s, timeout: 1s}":            "",
		"wait: {pixels: unchanged, stable_for: 1s, masks: [[0, 0, 1, 1]]}":  "",
		"wait: {pixels: unchanged, stable_for: 1s, masks: [[0, 0, 0, 1]]}":  "positive width,height",
		"wait: {pixels: unchanged, stable_for: 1s, masks: [[0, 0, 1, 0]]}":  "positive width,height",
		"wait: {pixels: unchanged, stable_for: 1s, masks: [[-1, 0, 1, 1]]}": "nonnegative x,y",
		"wait: {pixels: unchanged, stable_for: 1s, masks: [[0, -1, 1, 1]]}": "nonnegative x,y",
		"wait: {pixels: unchanged, stable_for: 1s, masks: [[0, 0, 1]]}":     "positive width,height",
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
		"idle: {file: busy, stable_for: 5s}":                             "",
		"idle: {file: busy, stable_for: 6s}":                             "app.idle.stable_for exceeds app.idle.timeout",
		"fixtures: [{path: a, content: x}]":                              "",
		"fixtures: [{path: a, from: b}]":                                 "",
		"fixtures: [{path: a, content: x, from: b}]":                     "sets both content and from",
		"idle: {file: busy}, fixtures: [{path: a, content: x, from: b}]": "sets both content and from",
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
	source = strings.Replace(minimalSpec, "  - name: test\n", "  - name: test\n    app: {idle: {file: busy, stable_for: 6s}}\n", 1)
	if _, err := Parse("app.kago.yaml", []byte(source)); err == nil || !strings.Contains(err.Error(), "app.kago.yaml:5: test: app.idle.stable_for exceeds") {
		t.Errorf("scenario app: %v", err)
	}
	source = strings.Replace(minimalSpec, "- shot: initial", "- {key: x, record: {name: op, until: {pixels: unchanged}}, stable_for: 1s}", 1)
	if _, err := Parse("record.kago.yaml", []byte(source)); err == nil || !strings.Contains(err.Error(), "record.until replaces the settling after this input") {
		t.Errorf("recorded stable_for: %v", err)
	}
}

// TestRetiredKeys names the v0.2.0 replacement of every removed key.
func TestRetiredKeys(t *testing.T) {
	for step, want := range map[string]string{
		"{key: x, measure: op}":    "measure is record since v0.2.0",
		"{wait: {stable_for: 1s}}": "write pixels: unchanged beside it",
	} {
		source := strings.Replace(minimalSpec, "- shot: initial", "- "+step, 1)
		if _, err := Parse("retired.kago.yaml", []byte(source)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", step, want, err)
		}
	}
	for growth, want := range map[string]string{
		"{measure: op, lte: 1.5}":                                    "rss_growth.measure is rss_growth.record since v0.2.0",
		"{record: op, at_most: 1.5}":                                 "rss_growth.at_most is rss_growth.lte since v0.2.0",
		"{record: {name: op, until: {pixels: unchanged}}, lte: 1.5}": "until belongs on the recorded input",
	} {
		source := strings.Replace(minimalSpec, "  - name: test\n", "  - name: test\n    assert: {rss_growth: "+growth+"}\n", 1)
		source = strings.Replace(source, "shot: initial", "repeat: {count: 2, steps: [{key: x, record: op}]}", 1)
		if _, err := Parse("retired.kago.yaml", []byte(source)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", growth, want, err)
		}
	}
}

// TestRecordNamesReadInLowercase reads a record's name in lowercase, so
// rss_growth finds it whatever its case and two spellings collide.
func TestRecordNamesReadInLowercase(t *testing.T) {
	source := strings.Replace(minimalSpec, "  - name: test\n", "  - name: test\n    assert: {rss_growth: {record: Op, lte: 1.5}}\n", 1)
	source = strings.Replace(source, "shot: initial", "repeat: {count: 2, steps: [{key: x, record: op}]}", 1)
	suite, err := Parse("case.kago.yaml", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if names, err := MetricNames(suite.Scenarios[0]); err != nil || names[1] != "test.op" {
		t.Fatal(names, err)
	}
	source = strings.Replace(minimalSpec, "shot: initial", "{key: x, record: Op}\n      - {key: x, record: op}", 1)
	if _, err := Parse("collision.kago.yaml", []byte(source)); err == nil {
		t.Fatal("records spelled Op and op were accepted as two metrics")
	}
}

func TestOutputWait(t *testing.T) {
	head := "version: '1'\napp: {command: x, size: [10, 10]}\nscenarios:\n  - name: a\n    steps:\n"
	spec, err := Parse("a.kago.yaml", []byte(head+"      - wait: {output: 'saved [0-9]+', timeout: 1s}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if w := spec.Scenarios[0].Steps[0].Wait; w.Condition() != ConditionOutput || w.Output != "saved [0-9]+" {
		t.Fatalf("wait %+v", w)
	}
	for step, want := range map[string]string{
		"      - wait: {output: '('}":                      "output",
		"      - wait: {output: a, file: b}":               "exactly one",
		"      - wait: {output: a, masks: [[0, 0, 1, 1]]}": "masks require",
	} {
		if _, err := Parse("a.kago.yaml", []byte(head+step+"\n")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", strings.TrimSpace(step), err, want)
		}
	}
}

func TestSubjectSizeAndCaptureNames(t *testing.T) {
	for steps, want := range map[string]string{
		"{resize: [0, 1]}":                                                   "dimensions",
		"{resize: [1, 0]}":                                                   "dimensions",
		"{resize: [321, 1]}":                                                 "exceeds app.size",
		"{resize: [1, 241]}":                                                 "exceeds app.size",
		"{resize: [1, 1], window: active}":                                   "subject",
		"{resize: [1, 1], record: a}":                                        "requires input",
		"{resize: [1, 1], after_input: false}":                               "requires input",
		"{resize: [1, 1], stable_for: 1s}":                                   "requires input",
		"{burst: [{resize: [1, 1]}]}":                                        "resize",
		"{resize: [1, 1]}, {click: [1, 0]}":                                  "outside client area",
		"{resize: [10, 10]}, {burst: [{drag: [0, 0, 9, 10]}]}":               "outside client area",
		"{repeat: {count: 2, steps: [{move: [20, 0]}, {resize: [20, 30]}]}}": "outside client area",
		"{resize: [1, 1], window: subject}, {click: [0, 0]}, {resize: [120, 80]}, {wheel: [119, 79, 1]}, {resize: [320, 240]}, {click: [319, 239]}": "",
		"{resize: [1, 1]}, {click: [20, 30], window: active}, {restart: {}}, {click: [319, 239]}":                                                   "",
		"{repeat: {count: 2, steps: [{shot: a}, {resize: [20, 30]}]}}":                                                                              "multiple client sizes",
		"{repeat: {count: 2, steps: [{shot: a, window: active}, {resize: [20, 30]}]}}":                                                              "",
		"{repeat: {count: 2, steps: [{resize: [20, 30]}, {shot: a}, {restart: {}}]}}":                                                               "",
		"{remember: a}, {shot: a}":                                   "duplicate",
		"{shot: a}, {remember: a}":                                   "duplicate",
		"{remember: a}, {remember: a}":                               "duplicate",
		"{same_as: missing}":                                         "earlier",
		"{same_as: a}, {remember: a}":                                "earlier",
		"{same_as: a}, {shot: a}":                                    "earlier",
		"{remember: a}, {wait: {screen: a}}":                         "names no shot",
		"{remember: a}, {restart: {}}, {same_as: a, window: active}": "",
		"{repeat: {count: 2, steps: [{remember: a}, {same_as: a}, {resize: [20, 30]}]}}": "",
	} {
		source := strings.Replace(minimalSpec, "steps:\n      - shot: initial", "steps: ["+steps+"]", 1)
		_, err := Parse("subject.kago.yaml", []byte(source))
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", steps, want, err)
		}
	}
}
