package spec

import (
	"strings"
	"testing"
)

// TestLoadErrorsNameTheKeyAndTheForm checks that a spec error names the key,
// the form a value takes, the actions a step holds and a likely spelling.
func TestLoadErrorsNameTheKeyAndTheForm(t *testing.T) {
	head := "version: '1'\napp: {command: x, size: [10, 10]}\nscenarios:\n  - name: a\n    steps:\n"
	for step, want := range map[string]string{
		"      - clik: [1, 2]":            `unknown key "clik" in Step; did you mean "click"?`,
		"      - zzzz: [1, 2]":            `unknown key "zzzz" in Step`,
		"      - click: {at: [1, 2]}":     "click: expected [x, y]",
		"      - drag: 1":                 "drag: expected [x1, y1, x2, y2]",
		"      - wheel: {x: 1}":           "wheel: expected [x, y, notches]",
		"      - wait: 1s":                "wait: expected a mapping of file, equals",
		"      - {key: x, click: [1, 1]}": "found key and click; split them into steps of their own",
		"      - {times: 2}":              "Step requires exactly one action or condition: repeat, key",
	} {
		_, err := Parse("a.kago.yaml", []byte(head+step+"\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", strings.TrimSpace(step), err, want)
		}
		if strings.Contains(step, "zzzz") && err != nil && strings.Contains(err.Error(), "did you mean") {
			t.Errorf("zzzz: suggested a key for a word far from every key: %v", err)
		}
	}
}

func TestVersionAcceptsTheNumberOne(t *testing.T) {
	rest := "app: {command: x, size: [10, 10]}\nscenarios:\n  - name: a\n    steps:\n      - shot: a\n"
	spec, err := Parse("a.kago.yaml", []byte("version: 1\n"+rest))
	if err != nil || spec.Version != "1" {
		t.Fatalf("version: 1 read as %+v, %v", spec, err)
	}
	if _, err := Parse("a.kago.yaml", []byte("version: 2\n"+rest)); err == nil || !strings.Contains(err.Error(), "version: must be '1'") {
		t.Fatalf("version: 2: %v", err)
	}
}

func TestEditDistance(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{{"", "", 0}, {"clik", "click", 1}, {"stable_fro", "stable_for", 2}, {"abc", "", 3}, {"kitten", "sitting", 3}} {
		if got := editDistance(tc.a, tc.b); got != tc.want {
			t.Errorf("editDistance(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}
