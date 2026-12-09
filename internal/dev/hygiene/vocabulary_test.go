package hygiene

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/spec"

	"pgregory.net/rapid"

	"github.com/nao1215/kago/internal/driver"
)

func TestVocabularyNames(t *testing.T) {
	if issues := CheckVocabulary(spec.Vocabulary(), spec.Kinds())["K009"]; len(issues) > 0 {
		t.Fatal(issues)
	}
}
func TestVocabularyNamesGuard(t *testing.T) {
	for _, key := range []string{"TIME_OUT", "deadline"} {
		words := spec.Vocabulary()
		w := words[0]
		w.Key = key
		words = append(words, w)
		if len(CheckVocabulary(words, spec.Kinds())["K009"]) == 0 {
			t.Fatal("accepted", key)
		}
	}
}
func TestVocabularyMeaning(t *testing.T) {
	if issues := CheckVocabulary(spec.Vocabulary(), spec.Kinds())["K010"]; len(issues) > 0 {
		t.Fatal(issues)
	}
	schema, err := spec.JSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	if issues := CheckSingleValue(schema, singleValues); len(issues) > 0 {
		t.Fatal(issues)
	}
}
func TestVocabularyMeaningGuard(t *testing.T) {
	badKind := spec.Vocabulary()
	badKind[0].Kind = "integer"
	if len(CheckVocabulary(badKind, spec.Kinds())["K010"]) == 0 {
		t.Fatal("loader/schema drift accepted")
	}
	words := spec.Vocabulary()
	words[0].Bindings["App"] = "Size"
	if len(CheckVocabulary(words, spec.Kinds())["K010"]) == 0 {
		t.Fatal("conflicting types accepted")
	}
	for _, shape := range []string{`{"const": true}`, `{"enum": ["on"]}`} {
		schema := []byte(`{"$defs": {"Wait": {"properties": {"ready": ` + shape + `}}}}`)
		if len(CheckSingleValue(schema, singleValues)) == 0 {
			t.Fatal("single-value kind accepted", shape)
		}
	}
	unused := append(spec.Kinds(), spec.Kind{Name: "unused", Type: reflect.TypeFor[string]()})
	if len(CheckVocabulary(spec.Vocabulary(), unused)["K010"]) == 0 {
		t.Fatal("unused kind accepted")
	}
}
func TestVocabularyCoverage(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(repository(t), "e2e", "*.kago.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var sources [][]byte
	for _, path := range paths {
		// #nosec G304 -- The glob enumerates repository spec fixtures.
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := spec.Parse(path, data); err != nil {
			t.Fatal(err)
		}
		sources = append(sources, data)
	}
	if missing := CheckCoverage(spec.Vocabulary(), sources); len(missing) > 0 {
		t.Fatal("e2e", missing)
	}
}
func TestVocabularyCoverageGuard(t *testing.T) {
	if len(CheckCoverage(spec.Vocabulary(), [][]byte{[]byte("version: '1'\n")})) == 0 {
		t.Fatal("missing keys accepted")
	}
}
func TestVocabularyGolden(t *testing.T) {
	if err := checkGenerated(repository(t)); err != nil {
		t.Fatal(err)
	}
}
func TestVocabularyGoldenGuard(t *testing.T) {
	if CheckGolden(spec.VocabularyReference(), []byte("changed")) == nil {
		t.Fatal("drift accepted")
	}
}

const formatFixture = `version: "1"
app: {command: app, size: [320, 240]}
scenarios:
  - name: test
    steps:
      - shot: initial
`

func TestFormatProperties(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		suite, err := spec.Parse("property.kago.yaml", []byte(formatFixture))
		if err != nil {
			t.Fatal(err)
		}
		suite.App.Fixtures = []spec.Fixture{{Path: "notes.txt", Content: rapid.String().Draw(t, "file text")}}
		suite.App.Env = map[string]string{"VALUE": rapid.String().Draw(t, "environment text")}
		s := &suite.Scenarios[0]
		for range rapid.IntRange(1, 12).Draw(t, "steps") {
			x, y := rapid.IntRange(0, 319).Draw(t, "x"), rapid.IntRange(0, 239).Draw(t, "y")
			point := literals(x, y)
			switch rapid.IntRange(0, 7).Draw(t, "kind") {
			case 0:
				s.Steps = append(s.Steps, spec.Step{Click: point, Times: 2, Button: "right"})
			case 1:
				text := rapid.String().Draw(t, "text")
				s.Steps = append(s.Steps, spec.Step{Type: &text})
			case 2:
				s.Steps = append(s.Steps, spec.Step{Wait: &spec.Wait{Pixels: spec.Unchanged, StableFor: duration(t, "10ms"), Timeout: duration(t, "1s"), Masks: spec.Rectangles{literals(x, y, 1, 1)}}})
			case 3:
				value := rapid.Bool().Draw(t, "after")
				s.Steps = append(s.Steps, spec.Step{Move: point, AfterInput: &value})
			case 4:
				key := rapid.SampledFrom([]string{"x", "ctrl-b", "shift-right"}).Draw(t, "key")
				s.Steps = append(s.Steps, spec.Step{Key: &key})
			case 5:
				s.Steps = append(s.Steps, spec.Step{Drag: literals(0, 0, x, y)})
			case 6:
				s.Steps = append(s.Steps, spec.Step{Wheel: literals(x, y, rapid.IntRange(-5, 5).Filter(func(n int) bool { return n != 0 }).Draw(t, "notches")), Mods: []driver.Modifier{driver.Ctrl}})
			case 7:
				channel := rapid.IntRange(0, 255).Draw(t, "channel")
				percent := float64(rapid.IntRange(0, 100).Draw(t, "percent"))
				s.Steps = append(s.Steps, spec.Step{Shot: &spec.Shot{Name: fmt.Sprintf("shot-%d", len(s.Steps)), Threshold: spec.Threshold{Channel: &channel, Percent: &percent}}})
			}
		}
		if err := CheckFormat(suite, spec.Format); err != nil {
			t.Fatal(err)
		}
	})
}

func TestFormatPropertiesGuard(t *testing.T) {
	suite, err := spec.Parse("guard.kago.yaml", []byte(formatFixture))
	if err != nil {
		t.Fatal(err)
	}
	broken := func(s *spec.Spec) ([]byte, error) {
		copySpec := *s
		copySpec.App.Command = new("changed")
		return spec.Format(&copySpec)
	}
	if err := CheckFormat(suite, broken); err == nil || !strings.Contains(err.Error(), "changed spec") {
		t.Fatalf("lossy formatter accepted: %v", err)
	}
	calls := 0
	unstable := func(s *spec.Spec) ([]byte, error) {
		data, err := spec.Format(s)
		calls++
		return append(data, []byte(strings.Repeat("\n", calls))...), err
	}
	if err := CheckFormat(suite, unstable); err == nil || !strings.Contains(err.Error(), "fixed point") {
		t.Fatalf("unstable formatter accepted: %v", err)
	}
}

// TestVocabularyMeasureNames accepts labels that only share leading
// characters with the scenario name: the scenario prefix is the name
// followed by a dot.
func TestVocabularyMeasureNames(t *testing.T) {
	for _, c := range []struct{ scenario, measure string }{
		{"test", "redraw"},
		{"s", "scroll"},
		{"open", "open-dialog"},
		{"zoom", "zoom-in"},
		{"Test", "test-redraw"},
		{"test", "tests.redraw"},
	} {
		source := strings.Replace(formatFixture, "shot: initial", "key: x\n        record: "+c.measure, 1)
		source = strings.Replace(source, "name: test", "name: "+c.scenario, 1)
		if _, err := spec.Parse("valid.kago.yaml", []byte(source)); err != nil {
			t.Error(c.scenario, c.measure, err)
		}
	}
}

func TestVocabularyMeasureNamesGuard(t *testing.T) {
	for _, name := range []string{"test", "test.redraw", "test.test"} {
		source := strings.Replace(formatFixture, "shot: initial", "key: x\n        record: "+name, 1)
		source = strings.Replace(source, "name: test", "name: Test", 1)
		_, err := spec.Parse("prefix.kago.yaml", []byte(source))
		if err == nil || !strings.Contains(err.Error(), "must not start with its scenario name") {
			t.Fatal("scenario prefix accepted", name, err)
		}
	}
}

// literals builds coordinates written as integers.
func literals(values ...int) []spec.Coordinate {
	out := make([]spec.Coordinate, len(values))
	for i, v := range values {
		out[i] = spec.Coordinate{Value: v}
	}
	return out
}

func duration(t *rapid.T, text string) spec.Duration {
	var d spec.Duration
	if err := d.UnmarshalJSON([]byte(strconv.Quote(text))); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestCheckedKinds(t *testing.T) { rule(t, "K029") }
func TestCheckedKindsGuard(t *testing.T) {
	kinds := append(spec.Kinds(), spec.Kind{Name: "names", Type: reflect.TypeFor[[]string](), JSON: "array"})
	if len(CheckCheckedKinds(kinds, uncheckedKinds)) == 0 {
		t.Fatal("unchecked kind accepted")
	}
	if len(CheckCheckedKinds(spec.Kinds(), map[string]string{"string": "x", "strings": "x", "boolean": "x", "duration": " "})) == 0 {
		t.Fatal("unchecked kind without a reason accepted")
	}
}

func TestReportKeys(t *testing.T) {
	if issues := CheckReportKeys(spec.Vocabulary(), scopeTypes(spec.Kinds())); len(issues) > 0 {
		t.Fatal(issues)
	}
	if issues := CheckNames(spec.Vocabulary(), spec.Kinds()); len(issues) > 0 {
		t.Fatal(issues)
	}
}

func TestReportKeysGuard(t *testing.T) {
	type renamed struct {
		// Times is serialized under another spelling.
		Times int `json:"count"`
	}
	type untagged struct {
		// Times is serialized under its Go name.
		Times int
		// Other marks the type as serialized.
		Other int `json:"other"`
	}
	words := []spec.Word{{Key: "times", Bindings: map[string]string{"Step": "Times"}}}
	for _, typ := range []reflect.Type{reflect.TypeFor[renamed](), reflect.TypeFor[untagged]()} {
		if len(CheckReportKeys(words, map[string]reflect.Type{"Step": typ})) == 0 {
			t.Fatal("report key drift accepted", typ)
		}
	}
	type item struct{}
	kinds := []spec.Kind{{Name: "Stability", Type: reflect.TypeFor[item](), JSON: "object"}, {Name: "Item[]", Type: reflect.TypeFor[[]item](), JSON: "array"}, {Name: "duration", Type: reflect.TypeFor[string]()}}
	for _, w := range []spec.Word{
		{Key: "settling", Kind: "duration", Bindings: map[string]string{"Spec": "Stable"}},
		{Key: "settling", Kind: "Stability", Bindings: map[string]string{"Spec": "Settling"}},
		{Key: "fixtures", Kind: "Item[]", Bindings: map[string]string{"App": "Fixtures"}},
	} {
		if len(CheckNames([]spec.Word{w}, kinds)) == 0 {
			t.Fatal("name drift accepted", w)
		}
	}
}
