package spec

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestScenarioOverridesKeyByKey writes each app and settling key alone in a
// scenario and requires every other key to keep the suite's value; env
// merges over the suite's name by name.
func TestScenarioOverridesKeyByKey(t *testing.T) {
	values := map[string]map[string][2]string{
		"App": {
			"window_title": {"a", "b"}, "timeout": {"1s", "2s"}, "command": {"a", "b"}, "shell": {"true", "false"},
			"env": {"{A: a}", "{B: b}"}, "cwd": {"x", "y"}, "size": {"[320, 240]", "[100, 100]"},
			"idle": {"{file: r}", "{file: s}"}, "quit": {"{file: q}", "{file: p}"}, "fixtures": {"[{path: a}]", "[{path: b}]"},
		},
		"Settling": {"masks": {"[[0, 0, 1, 1]]", "[]"}, "stable_for": {"1s", "2s"}, "timeout": {"10s", "20s"}, "after_input": {"true", "false"}},
	}
	merged := map[string]string{"env": "{A: a, B: b}"}
	block := func(scope string, override string, which int) string {
		var items []string
		for _, w := range scopeWords(scope) {
			v := values[scope][w.Key][0]
			if w.Key == override {
				v = values[scope][w.Key][which]
				if m, ok := merged[w.Key]; ok {
					v = m
				}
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
			r, e := got.Resolve(got.Scenarios[0]), expected.Resolve(expected.Scenarios[0])
			if !reflect.DeepEqual(r.App, e.App) || !reflect.DeepEqual(r.Settling, e.Settling) {
				t.Errorf("%s.%s: scenario override changed other keys\n got %+v %+v\nwant %+v %+v", key, w.Key, r.App, r.Settling, e.App, e.Settling)
			}
		}
	}
}

// TestIdleHolds pins atago's rules: without equals the file must be
// non-empty, equals folds CRLF and ignores one trailing newline per side, and
// a written empty equals requires an empty file.
func TestIdleHolds(t *testing.T) {
	for _, test := range []struct {
		equals  *string
		content string
		holds   bool
	}{
		{nil, "", false}, {nil, " ", true}, {nil, "127.0.0.1:80", true},
		{new(""), "", true}, {new(""), "\n", true}, {new(""), "busy", false}, {new(""), " ", false},
		{new("idle"), "idle", true}, {new("idle"), "idle\n", true}, {new("idle"), "idle\r\n", true}, {new("idle\n"), "idle", true},
		{new("idle"), "idle\n\n", false}, {new("idle"), " idle", false}, {new("idle"), "busy: decode", false}, {new("a\nb"), "a\r\nb\r\n", true},
	} {
		if got := (Probe{Equals: test.equals}).Holds(test.content); got != test.holds {
			t.Errorf("equals %v content %q: holds=%t", test.equals, test.content, got)
		}
	}
}

// TestDefaults pins the defaults a spec gets when it leaves the keys out.
func TestDefaults(t *testing.T) {
	settle := Settling{}.Settle()
	if settle.Quiet != 100*time.Millisecond || settle.Timeout != 10*time.Second || !settle.AfterInput {
		t.Fatalf("settling defaults %+v", settle)
	}
	if got := (Quit{}).Deadline(); got != 10*time.Second {
		t.Fatalf("quit timeout %s", got)
	}
}

// TestScenarioEmptyOverride writes an empty string over a suite value: the
// scenario's empty value wins, an empty command is reported as missing, and
// fmt keeps the empty value so the formatted spec resolves the same way.
func TestScenarioEmptyOverride(t *testing.T) {
	source := `version: "1"
app: {command: app, size: [320, 240], window_title: '^Editor$', cwd: sub}
scenarios:
  - name: test
    app: {window_title: "", cwd: ""}
    steps:
      - shot: initial
`
	parsed, err := Parse("empty.kago.yaml", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	data, err := Format(parsed)
	if err != nil {
		t.Fatal(err)
	}
	formatted, err := Parse("empty.kago.yaml", data)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Spec{parsed, formatted} {
		app := s.Resolve(s.Scenarios[0]).App
		if app.Title() != "" || app.Dir() != "" {
			t.Fatalf("empty overrides ignored: window_title %q cwd %q\n%s", app.Title(), app.Dir(), data)
		}
	}
	emptied := strings.Replace(source, `cwd: ""}`, `cwd: "", command: ""}`, 1)
	if _, err := Parse("empty.kago.yaml", []byte(emptied)); err == nil || !strings.Contains(err.Error(), "app.command is required") {
		t.Fatalf("empty command override: %v", err)
	}
}

// TestScenarioRemovesLifecycle removes the suite's idle and quit with false
// in a scenario, keeps them in other scenarios, and rejects false in the
// suite and true anywhere.
func TestScenarioRemovesLifecycle(t *testing.T) {
	source := `version: '1'
app: {command: app, size: [320, 240], idle: {file: idle}, quit: {file: quit}}
scenarios:
  - {name: plain, app: {idle: false, quit: false}, steps: [{key: x}]}
  - {name: gated, steps: [{key: x}]}
`
	suite, err := Parse("remove.kago.yaml", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	plain, gated := suite.Resolve(suite.Scenarios[0]), suite.Resolve(suite.Scenarios[1])
	if plain.App.Idle != nil || plain.App.Quit != nil || plain.Probe != nil {
		t.Fatalf("false kept the suite's lifecycle: %+v", plain.App)
	}
	if gated.App.Idle == nil || gated.App.Quit == nil || gated.Probe == nil {
		t.Fatalf("another scenario lost the suite's lifecycle: %+v", gated.App)
	}
	data, err := Format(suite)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Parse(suite.Path, data); err != nil || !reflect.DeepEqual(suite, again) {
		t.Fatalf("idle: false does not survive formatting: %v\n%s", err, data)
	}
	for bad, want := range map[string]string{
		"app: {command: app, size: [320, 240], idle: false}":                       "belong in a scenario's app",
		"app: {command: app, size: [320, 240], quit: false}":                       "belong in a scenario's app",
		"app: {command: app, size: [320, 240], idle: true}":                        "true is not a value",
		"app: {command: app, size: [320, 240], ready: {file: r}}":                  "app.ready is app.idle since v0.2.0",
		"app: {command: app, size: [320, 240], idle: {file: r}, ready: {file: r}}": "app.ready is app.idle since v0.2.0",
	} {
		source := strings.Replace(minimalSpec, "app: {command: app, size: [320, 240]}", bad, 1)
		if _, err := Parse("bad.kago.yaml", []byte(source)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", bad, want, err)
		}
	}
}

// TestFormatResolved prints every scenario with its merged app, settling and
// defaults, and the output parses to the same resolved behavior.
func TestFormatResolved(t *testing.T) {
	source := `version: '1'
app: {command: app, size: [320, 240], env: {LANG: C, FEATURE: old}, idle: {file: idle}}
settling: {stable_for: 200ms}
scenarios:
  - {name: changed, app: {env: {FEATURE: new}}, steps: [{key: x}]}
  - {name: plain, app: {idle: false, env: {HOME: /home/x}}, steps: [{key: x}]}
`
	suite, err := Parse("resolved.kago.yaml", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	data, err := FormatResolved(suite)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"FEATURE: new", "LANG: C", "HOME: ${workdir}/home", "XDG_CONFIG_HOME: ${workdir}/home/.config", "HOME: /home/x", "stable_for: 200ms", "after_input: true", "timeout: 5s", "channel: 40", "shell: false"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("resolved view lacks %q:\n%s", want, data)
		}
	}
	again, err := Parse(suite.Path, data)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	for i := range suite.Scenarios {
		got, want := again.Resolve(again.Scenarios[i]), suite.Resolve(suite.Scenarios[i])
		if got.Settling.Quiet != want.Settling.Quiet || got.Timeout != want.Timeout || (got.Probe == nil) != (want.Probe == nil) || got.App.Env["FEATURE"] != want.App.Env["FEATURE"] {
			t.Errorf("%s: resolved view changes the behavior\n got %+v\nwant %+v", suite.Scenarios[i].Name, got, want)
		}
	}
}

// TestInheritedSettlingOffRejectsStepSettling rejects a step's stable_for
// and a settling record when settling inherited from the suite is off, as
// when the step itself turns it off.
func TestInheritedSettlingOffRejectsStepSettling(t *testing.T) {
	for step, want := range map[string]string{
		"{key: x, stable_for: 1s}":                                 "after_input: false turns off",
		"{key: x, record: op}":                                     "add until",
		"{key: x, stable_for: 1s, after_input: true}":              "",
		"{key: x, record: {name: op, until: {pixels: unchanged}}}": "",
	} {
		source := strings.Replace(minimalSpec, "app: {command: app, size: [320, 240]}", "app: {command: app, size: [320, 240]}\nsettling: {after_input: false}", 1)
		source = strings.Replace(source, "- shot: initial", "- "+step, 1)
		_, err := Parse("inherited.kago.yaml", []byte(source))
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", step, want, err)
		}
	}
}

// TestPrivateHomeWindows gives Windows programs a private profile and keeps
// its AppData directories out of the home elsewhere, where they would show
// in the application's file dialogs.
func TestPrivateHomeWindows(t *testing.T) {
	keys := func(goos string) map[string]string {
		m := map[string]string{}
		for _, entry := range privateHome(goos) {
			m[entry.Key] = entry.Dir
		}
		return m
	}
	windows := keys("windows")
	for key, dir := range map[string]string{"HOME": "home", "USERPROFILE": "home", "APPDATA": "home/AppData/Roaming", "LOCALAPPDATA": "home/AppData/Local"} {
		if windows[key] != dir {
			t.Errorf("windows %s=%q, want %q", key, windows[key], dir)
		}
	}
	for _, goos := range []string{"linux", "darwin"} {
		for key, dir := range keys(goos) {
			if strings.Contains(dir, "AppData") || key == "USERPROFILE" {
				t.Errorf("%s gets %s=%q", goos, key, dir)
			}
		}
	}
}
