package spec

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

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
			r, e := got.Resolve(got.Scenarios[0]), expected.Resolve(expected.Scenarios[0])
			if !reflect.DeepEqual(r.App, e.App) || !reflect.DeepEqual(r.Settling, e.Settling) {
				t.Errorf("%s.%s: scenario override changed other keys\n got %+v %+v\nwant %+v %+v", key, w.Key, r.App, r.Settling, e.App, e.Settling)
			}
		}
	}
}

// TestReadyHolds pins atago's rules: without equals the file must be
// non-empty, and equals folds CRLF and ignores one trailing newline per side.
func TestReadyHolds(t *testing.T) {
	for _, test := range []struct {
		equals, content string
		holds           bool
	}{
		{"", "", false}, {"", " ", true}, {"", "127.0.0.1:80", true},
		{"idle", "idle", true}, {"idle", "idle\n", true}, {"idle", "idle\r\n", true}, {"idle\n", "idle", true},
		{"idle", "idle\n\n", false}, {"idle", " idle", false}, {"idle", "busy: decode", false}, {"a\nb", "a\r\nb\r\n", true},
	} {
		if got := (Probe{Equals: test.equals}).Holds(test.content); got != test.holds {
			t.Errorf("equals %q content %q: holds=%t", test.equals, test.content, got)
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
