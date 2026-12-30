package spec

import (
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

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
  size: [320, 240]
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

// TestFormatQuotedMap prints a map with a key block style cannot hold, a
// newline, as one quoted flow mapping and reads it back unchanged.
func TestFormatQuotedMap(t *testing.T) {
	spec, err := Parse("flow.kago.yaml", []byte(minimalSpec))
	if err != nil {
		t.Fatal(err)
	}
	spec.App.Env = map[string]string{"B": "2", "a\nb": "1"}
	data, err := Format(spec)
	if err != nil {
		t.Fatal(err)
	}
	if want := `  env: {"B": "2", "a\nb": "1"}` + "\n"; !strings.Contains(string(data), want) {
		t.Fatalf("got\n%s\nwant a line %q", data, want)
	}
	again, err := Parse(spec.Path, data)
	if err != nil || !reflect.DeepEqual(spec, again) {
		t.Fatalf("%v\n%s", err, data)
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
