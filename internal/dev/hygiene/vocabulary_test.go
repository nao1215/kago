package hygiene

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"pgregory.net/rapid"

	"github.com/nao1215/kago/internal/cli"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/engine"
)

func TestVocabularyNames(t *testing.T) {
	if issues := CheckVocabulary(engine.Vocabulary(), engine.Kinds())["K009"]; len(issues) > 0 {
		t.Fatal(issues)
	}
}
func TestVocabularyNamesGuard(t *testing.T) {
	for _, key := range []string{"TIME_OUT", "deadline"} {
		words := engine.Vocabulary()
		w := words[0]
		w.Key = key
		words = append(words, w)
		if len(CheckVocabulary(words, engine.Kinds())["K009"]) == 0 {
			t.Fatal("accepted", key)
		}
	}
}
func TestVocabularyMeaning(t *testing.T) {
	if issues := CheckVocabulary(engine.Vocabulary(), engine.Kinds())["K010"]; len(issues) > 0 {
		t.Fatal(issues)
	}
	schema, err := engine.JSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	if issues := CheckSingleValue(schema, singleValues); len(issues) > 0 {
		t.Fatal(issues)
	}
}
func TestVocabularyMeaningGuard(t *testing.T) {
	badKind := engine.Vocabulary()
	badKind[0].Kind = "integer"
	if len(CheckVocabulary(badKind, engine.Kinds())["K010"]) == 0 {
		t.Fatal("loader/schema drift accepted")
	}
	words := engine.Vocabulary()
	words[0].Bindings["App"] = "Size"
	if len(CheckVocabulary(words, engine.Kinds())["K010"]) == 0 {
		t.Fatal("conflicting types accepted")
	}
	for _, shape := range []string{`{"const": true}`, `{"enum": ["on"]}`} {
		schema := []byte(`{"$defs": {"Wait": {"properties": {"ready": ` + shape + `}}}}`)
		if len(CheckSingleValue(schema, singleValues)) == 0 {
			t.Fatal("single-value kind accepted", shape)
		}
	}
	unused := append(engine.Kinds(), engine.Kind{Name: "unused", Type: reflect.TypeFor[string]()})
	if len(CheckVocabulary(engine.Vocabulary(), unused)["K010"]) == 0 {
		t.Fatal("unused kind accepted")
	}
}
func TestVocabularyCoverage(t *testing.T) {
	for _, dir := range []string{"examples", "e2e"} {
		paths, err := filepath.Glob(filepath.Join(repository(t), dir, "*.kago.yaml"))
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
			if _, err := engine.Parse(path, data); err != nil {
				t.Fatal(err)
			}
			sources = append(sources, data)
		}
		if missing := CheckCoverage(engine.Vocabulary(), sources); len(missing) > 0 {
			t.Fatal(dir, missing)
		}
	}
}
func TestVocabularyCoverageGuard(t *testing.T) {
	if len(CheckCoverage(engine.Vocabulary(), [][]byte{[]byte("version: '1'\n")})) == 0 {
		t.Fatal("missing keys accepted")
	}
}
func TestVocabularyGolden(t *testing.T) {
	if err := checkGenerated(repository(t)); err != nil {
		t.Fatal(err)
	}
}
func TestVocabularyGoldenGuard(t *testing.T) {
	if CheckGolden(engine.VocabularyReference(), []byte("changed")) == nil {
		t.Fatal("drift accepted")
	}
}
func TestDiagnostics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.kago.yaml")
	if err := os.WriteFile(path, []byte("version: ["), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"unknown"}, {"run", "--bad"}, {"snapshot"}, {"explain", "KGO9999"}, {"fmt", path}, {"run", path}} {
		var out bytes.Buffer
		code := cli.Run(context.Background(), args, &out, &out)
		if code < 2 {
			t.Fatalf("fixture did not fail: %v", args)
		}
		if err := CheckDiagnostic(code, out.String()); err != nil {
			t.Fatal(args, err, out.String())
		}
	}
}
func TestDiagnosticsGuard(t *testing.T) {
	guard(t, "K008", "internal/cli/cli.go", `package cli; import "fmt"; func bad(stderr io.Writer){fmt.Fprintln(stderr,"uncoded")}`)
	for _, message := range []string{"plain error", "KGO9999: unregistered", "KGO4002: wrong class"} {
		if CheckDiagnostic(3, message) == nil {
			t.Fatal("uncoded error accepted", message)
		}
	}
}

func TestErrorGolden(t *testing.T) {
	root := repository(t)
	if issues := CheckErrorGolden(filepath.Join(root, ErrorFixtures), os.DirFS(filepath.Join(root, "internal/engine"))); len(issues) > 0 {
		t.Fatal(strings.Join(issues, "\n"))
	}
}

func TestErrorGoldenGuard(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		"errors.golden":   "bad.kago.yaml KGO2002: bad.kago.yaml:1: wrong\n",
		"bad.kago.yaml":   "version: '1'\nunknown: x\n",
		"valid.kago.yaml": "version: '1'\napp: {command: app, size: [1, 1]}\nscenarios: [{name: s, steps: [{key: x}]}]\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	engineDir := fstest.MapFS{"spec.go": {Data: []byte("package engine\nfunc validateX() error { return fmt.Errorf(\"never shown %s\", x) }")}, "vocabulary.go": {Data: []byte("package engine")}, "variables.go": {Data: []byte("package engine")}}
	issues := strings.Join(CheckErrorGolden(dir, engineDir), "\n")
	for _, want := range []string{"bad.kago.yaml prints", "valid.kago.yaml loads without an error", `no error fixture shows "never shown %s"`} {
		if !strings.Contains(issues, want) {
			t.Fatal("accepted:", want, issues)
		}
	}
}

func TestSpecDiagnostics(t *testing.T) {
	root := filepath.Join(repository(t), "e2e/atago")
	// #nosec G304 -- The path selects the repository atago contract fixture.
	data, err := os.ReadFile(filepath.Join(root, "cli.atago.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckSpecDiagnostics(data, os.DirFS(root)); err != nil {
		t.Fatal(err)
	}
}

func TestSpecDiagnosticsGuard(t *testing.T) {
	if CheckSpecDiagnostics([]byte("scenarios: []"), fstest.MapFS{}) == nil {
		t.Fatal("missing diagnostic contracts accepted")
	}
	data := []byte("scenarios: [{steps: [{assert: {exit_code: 2, stderr: {snapshot: error.txt}}}]}]")
	for _, text := range []string{"plain error", "KGO2001: no line", "KGO9999: bad.yaml:1: unknown"} {
		if CheckSpecDiagnostics(data, fstest.MapFS{"error.txt": {Data: []byte(text)}}) == nil {
			t.Fatal("invalid diagnostic snapshot accepted", text)
		}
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
		spec, err := engine.Parse("property.kago.yaml", []byte(formatFixture))
		if err != nil {
			t.Fatal(err)
		}
		spec.App.Fixtures = []engine.Fixture{{Path: "notes.txt", Content: rapid.String().Draw(t, "file text")}}
		spec.App.Env = map[string]string{"VALUE": rapid.String().Draw(t, "environment text")}
		s := &spec.Scenarios[0]
		for range rapid.IntRange(1, 12).Draw(t, "steps") {
			point := []int{rapid.IntRange(0, 319).Draw(t, "x"), rapid.IntRange(0, 239).Draw(t, "y")}
			switch rapid.IntRange(0, 7).Draw(t, "kind") {
			case 0:
				s.Steps = append(s.Steps, engine.Step{Click: point, Times: 2, Button: "right"})
			case 1:
				text := rapid.String().Draw(t, "text")
				s.Steps = append(s.Steps, engine.Step{Type: &text})
			case 2:
				s.Steps = append(s.Steps, engine.Step{Wait: &engine.Wait{StableFor: duration(t, "10ms"), Timeout: duration(t, "1s"), Masks: [][]int{{point[0], point[1], 1, 1}}}})
			case 3:
				value := rapid.Bool().Draw(t, "after")
				s.Steps = append(s.Steps, engine.Step{Move: point, AfterInput: &value})
			case 4:
				key := rapid.SampledFrom([]string{"x", "ctrl-b", "shift-right"}).Draw(t, "key")
				s.Steps = append(s.Steps, engine.Step{Key: &key})
			case 5:
				s.Steps = append(s.Steps, engine.Step{Drag: []int{0, 0, point[0], point[1]}})
			case 6:
				s.Steps = append(s.Steps, engine.Step{Wheel: []int{point[0], point[1], rapid.IntRange(-5, 5).Filter(func(n int) bool { return n != 0 }).Draw(t, "notches")}, Mods: []driver.Modifier{driver.Ctrl}})
			case 7:
				channel := rapid.IntRange(0, 255).Draw(t, "channel")
				percent := float64(rapid.IntRange(0, 100).Draw(t, "percent"))
				s.Steps = append(s.Steps, engine.Step{Shot: &engine.Shot{Name: fmt.Sprintf("shot-%d", len(s.Steps)), Threshold: engine.Threshold{Channel: &channel, Percent: &percent}}})
			}
		}
		if err := CheckFormat(spec, engine.Format); err != nil {
			t.Fatal(err)
		}
	})
}

func TestFormatPropertiesGuard(t *testing.T) {
	spec, err := engine.Parse("guard.kago.yaml", []byte(formatFixture))
	if err != nil {
		t.Fatal(err)
	}
	broken := func(s *engine.Spec) ([]byte, error) {
		copySpec := *s
		copySpec.App.Command = "changed"
		return engine.Format(&copySpec)
	}
	if err := CheckFormat(spec, broken); err == nil || !strings.Contains(err.Error(), "changed spec") {
		t.Fatalf("lossy formatter accepted: %v", err)
	}
	calls := 0
	unstable := func(s *engine.Spec) ([]byte, error) {
		data, err := engine.Format(s)
		calls++
		return append(data, []byte(strings.Repeat("\n", calls))...), err
	}
	if err := CheckFormat(spec, unstable); err == nil || !strings.Contains(err.Error(), "fixed point") {
		t.Fatalf("unstable formatter accepted: %v", err)
	}
}

func TestVocabularyMeasureNames(t *testing.T) {
	source := strings.Replace(formatFixture, "shot: initial", "key: x\n        measure: redraw", 1)
	if _, err := engine.Parse("valid.kago.yaml", []byte(source)); err != nil {
		t.Fatal(err)
	}
}

func TestVocabularyMeasureNamesGuard(t *testing.T) {
	for _, name := range []string{"test", "test.redraw", "test-redraw"} {
		source := strings.Replace(formatFixture, "shot: initial", "key: x\n        measure: "+name, 1)
		source = strings.Replace(source, "name: test", "name: Test", 1)
		_, err := engine.Parse("prefix.kago.yaml", []byte(source))
		if err == nil || !strings.Contains(err.Error(), "must not start with its scenario name") {
			t.Fatal("scenario prefix accepted", name, err)
		}
	}
}

func TestResolveGuard(t *testing.T) {
	kinds := engine.Kinds()
	for i, k := range kinds {
		if k.Name == "workdir_file" {
			kinds[i].Resolve = func(string, string) (string, error) { return "", fmt.Errorf("seeded refusal") }
		}
	}
	if len(CheckResolve(engine.Vocabulary(), kinds, engine.Parse)) == 0 {
		t.Fatal("parse/run path drift accepted")
	}
	guard(t, "K016", "internal/engine/engine.go", "package engine\nimport \"path/filepath\"\nfunc (e *execution) quit() string { return filepath.Join(e.work, \"quit\") }")
}

func TestBindingEquivalence(t *testing.T) {
	if issues := CheckBindingEquivalence(engine.Vocabulary(), engine.Kinds(), engine.Parse); len(issues) > 0 {
		t.Fatal(strings.Join(issues, "\n"))
	}
	if issues := CheckResolve(engine.Vocabulary(), engine.Kinds(), engine.Parse); len(issues) > 0 {
		t.Fatal(strings.Join(issues, "\n"))
	}
}

func TestBindingEquivalenceGuard(t *testing.T) {
	// A parser that rejects one timeout only inside settling stands for a value rule written outside the kind table.
	scoped := func(path string, data []byte) (*engine.Spec, error) {
		if bytes.Contains(data, []byte("settling: {timeout: 1s")) || bytes.Contains(data, []byte("stable_for: 1ns, timeout: 1s}")) {
			return nil, fmt.Errorf("seeded settling-only rule")
		}
		return engine.Parse(path, data)
	}
	issues := CheckBindingEquivalence(engine.Vocabulary(), engine.Kinds(), scoped)
	if len(issues) == 0 || !strings.Contains(strings.Join(issues, "\n"), "timeout: value 1s") {
		t.Fatal("scope-specific value rule accepted", issues)
	}
	words := engine.Vocabulary()
	for i := range words {
		if words[i].Key == "timeout" {
			words[i].Kind = "missing"
		}
	}
	if len(CheckBindingEquivalence(words, engine.Kinds(), engine.Parse)) == 0 {
		t.Fatal("reused key without boundary samples accepted")
	}
}

func duration(t *rapid.T, text string) engine.Duration {
	d, err := engine.ParseDuration(text)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestCheckedKinds(t *testing.T) { rule(t, "K029") }
func TestCheckedKindsGuard(t *testing.T) {
	kinds := append(engine.Kinds(), engine.Kind{Name: "names", Type: reflect.TypeFor[[]string](), JSON: "array"})
	if len(CheckCheckedKinds(kinds, uncheckedKinds)) == 0 {
		t.Fatal("unchecked kind accepted")
	}
	if len(CheckCheckedKinds(engine.Kinds(), map[string]string{"string": "x", "strings": "x", "boolean": "x", "duration": " "})) == 0 {
		t.Fatal("unchecked kind without a reason accepted")
	}
}

func TestReportKeys(t *testing.T) {
	if issues := CheckReportKeys(engine.Vocabulary(), scopeTypes(engine.Kinds())); len(issues) > 0 {
		t.Fatal(issues)
	}
	if issues := CheckNames(engine.Vocabulary(), engine.Kinds()); len(issues) > 0 {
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
	words := []engine.Word{{Key: "times", Bindings: map[string]string{"Step": "Times"}}}
	for _, typ := range []reflect.Type{reflect.TypeFor[renamed](), reflect.TypeFor[untagged]()} {
		if len(CheckReportKeys(words, map[string]reflect.Type{"Step": typ})) == 0 {
			t.Fatal("report key drift accepted", typ)
		}
	}
	type item struct{}
	kinds := []engine.Kind{{Name: "Stability", Type: reflect.TypeFor[item](), JSON: "object"}, {Name: "Item[]", Type: reflect.TypeFor[[]item](), JSON: "array"}, {Name: "duration", Type: reflect.TypeFor[string]()}}
	for _, w := range []engine.Word{
		{Key: "settling", Kind: "duration", Bindings: map[string]string{"Spec": "Stable"}},
		{Key: "settling", Kind: "Stability", Bindings: map[string]string{"Spec": "Settling"}},
		{Key: "fixtures", Kind: "Item[]", Bindings: map[string]string{"App": "Fixtures"}},
	} {
		if len(CheckNames([]engine.Word{w}, kinds)) == 0 {
			t.Fatal("name drift accepted", w)
		}
	}
}
