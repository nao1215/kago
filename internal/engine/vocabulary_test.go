package engine

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/diag"
	"pgregory.net/rapid"
)

func TestRemovedVocabulary(t *testing.T) {
	for _, step := range []string{"stable: {quiet: 1s}", "ready: {}", "until: {shot: initial}", "double_click: [1, 1]", "right_click: [1, 1]", "wait: 1s", "wait: {for: 500}", "wait: {ready: false}", "wait: {delay: 1s, stable_for: 1s}", "wait: {stable: 1s}", "wait: {for: 1s}", "click: [1, 1], count: 2"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("shot: initial"), []byte(step))
		if _, err := Parse("removed.kago.yaml", source); err == nil {
			t.Fatal(step)
		}
	}
}

func TestFormatControlCharacters(t *testing.T) {
	for _, value := range []string{"\t", "\x00", "\r\n", "\u2028", " "} {
		spec, err := Parse("control.kago.yaml", []byte(minimalSpec))
		if err != nil {
			t.Fatal(err)
		}
		spec.App.Fixtures = []Fixture{{Path: "notes.txt", Content: value}}
		spec.App.Env = map[string]string{"VALUE": value}
		spec.Scenarios[0].Steps = append(spec.Scenarios[0].Steps, Step{Type: &value})
		data, err := Format(spec)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse(spec.Path, data)
		if err != nil || !reflect.DeepEqual(spec, again) {
			t.Fatalf("value %q: %v\n%s", value, err, data)
		}
	}
}

func TestWindowVocabulary(t *testing.T) {
	for _, target := range []string{"active", "subject"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("shot: initial"), []byte("shot: initial\n        window: "+target))
		spec, err := Parse("window.kago.yaml", source)
		if err != nil {
			t.Fatal(err)
		}
		formatted, err := Format(spec)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse(spec.Path, formatted)
		if err != nil || !reflect.DeepEqual(spec, again) {
			t.Fatal("window round trip", err)
		}
	}
	for _, target := range []string{"focused", "42", "true", "{}", "''"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("shot: initial"), []byte("shot: initial\n        window: "+target))
		if _, err := Parse("window.kago.yaml", source); err == nil {
			t.Fatalf("accepted window %s", target)
		}
	}
}

func TestCaptureAndStartupVocabulary(t *testing.T) {
	for _, patch := range []string{"timeout: 45s", "window_title: '^Demo$'"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("app: {"), []byte("app: {"+patch+", "))
		if _, err := Parse("startup.kago.yaml", source); err != nil {
			t.Fatal(err)
		}
	}
	for _, shot := range []string{"{name: initial, allow_blank: true}", "{name: initial, allow_blank: false}"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("shot: initial"), []byte("shot: "+shot))
		if _, err := Parse("blank.kago.yaml", source); err != nil {
			t.Fatal(err)
		}
	}
	for _, patch := range []string{"timeout: 0s", "window_title: '['"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("app: {"), []byte("app: {"+patch+", "))
		if _, err := Parse("startup.kago.yaml", source); err == nil {
			t.Fatal("accepted", patch)
		}
	}
}

// TestMigratedSpellings rejects every spelling the atago alignment replaced
// with a diagnostic naming the replacement, as the key chord migration does.
func TestMigratedSpellings(t *testing.T) {
	for patch, want := range map[string]string{
		"app: {command: app, args: [x], size: [320, 240]}":                      "write the arguments in command",
		"app: {command: app, signal: {file: r, value: idle}, size: [320, 240]}": "write ready:",
		"app: {command: app, files: {a: b}, size: [320, 240]}":                  "write fixtures:",
		"app: {command: app, copy_files: {a: b}, size: [320, 240]}":             "from:",
		"app: {command: app, env: {HOME: '{{work}}/home'}, size: [320, 240]}":   "replaced by atago's ${workdir}",
		"app: {command: app, ready: {file: r, value: idle}, size: [320, 240]}":  `unknown key "value"`,
	} {
		source := strings.Replace(minimalSpec, "app: {command: app, size: [320, 240]}", patch, 1)
		_, err := Parse("migrated.kago.yaml", []byte(source))
		if code, _ := diag.Of(err); code != diag.Spec || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "migrated.kago.yaml:") {
			t.Errorf("%s: %v", patch, err)
		}
	}
	source := strings.Replace(minimalSpec, "app: {command: app, size: [320, 240]}", "app: {command: app, size: [320, 240], ready: {file: r}}", 1)
	source = strings.Replace(source, "shot: initial", "wait: {ready: true}", 1)
	if _, err := Parse("migrated.kago.yaml", []byte(source)); err == nil || !strings.Contains(err.Error(), "write app_ready: true") {
		t.Errorf("wait.ready: %v", err)
	}
}

// TestFormatBlockStyle prints block mappings, plain scalars where YAML reads
// them back unchanged, and sorted map keys.
func TestFormatBlockStyle(t *testing.T) {
	source := strings.Replace(minimalSpec, "app: {command: app, size: [320, 240]}", `app: {command: 'app "a b"', size: [320, 240], env: {Z: '1', A: '${workdir}/a', T: "\t"}, fixtures: [{path: n, content: "x\ny\n"}]}`, 1)
	spec, err := Parse("block.kago.yaml", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	data, err := Format(spec)
	if err != nil {
		t.Fatal(err)
	}
	want := `version: "1"
app:
  command: app "a b"
  env:
    A: ${workdir}/a
    T: "\t"
    Z: "1"
  size:
  - 320
  - 240
  fixtures:
  - path: "n"
    content: |
      x
      y
scenarios:
- name: test
  steps:
  - shot:
      name: initial
`
	if string(data) != want {
		t.Fatalf("got\n%s", data)
	}
}

// TestFormatProperties round-trips arbitrary text through every string field.
func TestFormatProperties(t *testing.T) {
	spec, err := Parse("prop.kago.yaml", []byte(minimalSpec))
	if err != nil {
		t.Fatal(err)
	}
	rapid.Check(t, func(t *rapid.T) {
		// A reference or the old work variable is a spec error in type, not a formatting case.
		text := strings.NewReplacer("$", "", "{{", "").Replace(rapid.String().Draw(t, "text"))
		key := rapid.StringMatching(`[A-Za-z_][A-Za-z0-9_ .:#-]{0,8}`).Draw(t, "key")
		s := *spec
		s.App.Env = map[string]string{key: text}
		s.App.Fixtures = []Fixture{{Path: "f", Content: text}}
		s.Scenarios = []Scenario{{Name: "test", Steps: []Step{{Type: &text}, {Shot: &Shot{Name: "initial"}}}}}
		data, err := Format(&s)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse(s.Path, data)
		if err != nil || !reflect.DeepEqual(&s, again) {
			t.Fatalf("%q: %v\n%s", text, err, data)
		}
	})
}
