package engine

import (
	"bytes"
	"fmt"
	"os"
	"reflect"
	"testing"

	"pgregory.net/rapid"
)

func TestGeneratedVocabulary(t *testing.T) {
	schema, err := JSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]byte{"../../schema/kago.schema.json": schema, "../../schema/vocabulary.txt": VocabularyReference()} {
		// #nosec G304 -- These paths name generated repository fixtures.
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s drifted; run go tool kagodev generate", path)
		}
	}
}
func TestFormatProperties(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		spec, err := Parse("property.kago.yaml", []byte(minimalSpec))
		if err != nil {
			t.Fatal(err)
		}
		spec.App.Files = map[string]string{"notes.txt": rapid.String().Draw(t, "file text")}
		spec.App.Env = map[string]string{"VALUE": rapid.String().Draw(t, "environment text")}
		s := &spec.Scenarios[0]
		for range rapid.IntRange(1, 12).Draw(t, "steps") {
			point := []int{rapid.IntRange(0, 319).Draw(t, "x"), rapid.IntRange(0, 239).Draw(t, "y")}
			switch rapid.IntRange(0, 7).Draw(t, "kind") {
			case 0:
				s.Steps = append(s.Steps, Step{Click: point, Count: 2, Button: "right"})
			case 1:
				text := rapid.String().Draw(t, "text")
				s.Steps = append(s.Steps, Step{Type: &text})
			case 2:
				s.Steps = append(s.Steps, Step{Wait: &Wait{Stable: "10ms", Timeout: "1s", Masks: [][]int{{point[0], point[1], 1, 1}}}})
			case 3:
				value := rapid.Bool().Draw(t, "after")
				s.Steps = append(s.Steps, Step{Move: point, AfterInput: &value})
			case 4:
				key := rapid.SampledFrom([]string{"x", "ctrl+b", "shift+Right"}).Draw(t, "key")
				s.Steps = append(s.Steps, Step{Key: &key})
			case 5:
				s.Steps = append(s.Steps, Step{Drag: []int{0, 0, point[0], point[1]}})
			case 6:
				s.Steps = append(s.Steps, Step{Wheel: []int{point[0], point[1], rapid.IntRange(-5, 5).Filter(func(n int) bool { return n != 0 }).Draw(t, "notches")}, Modifiers: []string{"ctrl"}})
			case 7:
				channel := rapid.IntRange(0, 255).Draw(t, "channel")
				percent := float64(rapid.IntRange(0, 100).Draw(t, "percent"))
				s.Steps = append(s.Steps, Step{Shot: &Shot{Name: fmt.Sprintf("shot-%d", len(s.Steps)), Threshold: Threshold{Channel: &channel, Percent: &percent}}})
			}
		}
		printed, err := Format(spec)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse(spec.Path, printed)
		if err != nil {
			t.Fatalf("%v\n%s", err, printed)
		}
		if !reflect.DeepEqual(spec, again) {
			t.Fatalf("round trip changed value\n%#v\n%#v", spec, again)
		}
		fixed, err := Format(again)
		if err != nil || !bytes.Equal(printed, fixed) {
			t.Fatal("format is not a fixed point", err)
		}
	})
}
func TestRemovedVocabulary(t *testing.T) {
	for _, step := range []string{"stable: {quiet: 1s}", "ready: {}", "until: {shot: initial}", "double_click: [1, 1]", "right_click: [1, 1]", "wait: 1s", "wait: {for: 500}", "wait: {ready: false}", "wait: {for: 1s, stable: 1s}"} {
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
		spec.App.Files = map[string]string{"tab\tname": value}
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
