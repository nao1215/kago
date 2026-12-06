package hygiene

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/nao1215/kago/internal/cli"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/engine"
)

var synonyms = [][]string{{"timeout", "deadline", "limit"}, {"wait", "delay", "pause", "sleep"}, {"mask", "masks", "ignore", "exclude"}, {"threshold", "tolerance"}, {"path", "file"}, {"size", "dimensions"}, {"name", "id"}, {"equals", "is", "match"}}

// CheckVocabulary rejects duplicate spellings and conflicting scope contracts.
func CheckVocabulary(words []engine.Word) map[string][]string {
	findings := map[string][]string{}
	seen := map[string]bool{}
	types := map[string]reflect.Type{"Repeat": reflect.TypeFor[engine.Repeat](), "Expect": reflect.TypeFor[engine.Expect](), "RSSGrowth": reflect.TypeFor[engine.RSSGrowth](), "Spec": reflect.TypeFor[engine.Spec](), "App": reflect.TypeFor[engine.App](), "Suite": reflect.TypeFor[engine.Suite](), "Signal": reflect.TypeFor[engine.Signal](), "Stability": reflect.TypeFor[engine.Stability](), "Threshold": reflect.TypeFor[engine.Threshold](), "Scenario": reflect.TypeFor[engine.Scenario](), "Step": reflect.TypeFor[engine.Step](), "Wait": reflect.TypeFor[engine.Wait](), "Shot": reflect.TypeFor[engine.Shot]()}
	normalize := func(key string) string {
		return strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(key))
	}
	for _, w := range words {
		key := normalize(w.Key)
		if seen[key] {
			findings["K009"] = append(findings["K009"], "duplicate key "+key)
		}
		seen[key] = true
		if issues := checkBindings(w, types); len(issues) > 0 {
			findings["K010"] = append(findings["K010"], issues...)
		}
	}
	for _, group := range synonyms {
		count := 0
		for _, key := range group {
			if seen[normalize(key)] {
				count++
			}
		}
		if count > 1 {
			findings["K009"] = append(findings["K009"], "synonym keys: "+strings.Join(group, "/"))
		}
	}
	return findings
}

// CheckCoverage requires every key to occur in the supplied spec collection.
func CheckCoverage(words []engine.Word, sources [][]byte) []string {
	used := map[string]bool{}
	for _, source := range sources {
		tree, err := parser.ParseBytes(source, 0)
		if err != nil {
			return []string{err.Error()}
		}
		for _, doc := range tree.Docs {
			collectWords(doc.Body, "Spec", words, used)
		}
	}
	var missing []string
	for _, w := range words {
		if !used[w.Key] {
			missing = append(missing, w.Key)
		}
	}
	return missing
}
func collectWords(node ast.Node, scope string, words []engine.Word, used map[string]bool) {
	if strings.HasSuffix(scope, "[]") {
		if seq, ok := node.(*ast.SequenceNode); ok {
			for _, n := range seq.Values {
				collectWords(n, strings.TrimSuffix(scope, "[]"), words, used)
			}
		}
		return
	}
	mapping, ok := node.(ast.MapNode)
	if !ok {
		return
	}
	it := mapping.MapRange()
	for it.Next() {
		key, ok := it.Key().(*ast.StringNode)
		if !ok {
			continue
		}
		for _, w := range words {
			if w.Key == key.Value && w.Bindings[scope] != "" {
				used[w.Key] = true
				collectWords(it.Value(), w.Kind, words, used)
			}
		}
	}
}

// CheckGolden compares a generated listing with the reviewed vocabulary.
func CheckGolden(want, got []byte) error {
	if !bytes.Equal(want, got) {
		return fmt.Errorf("vocabulary listing drifted; regenerate and review the diff")
	}
	return nil
}

var codePattern = regexp.MustCompile(`\bKGO[2-6][0-9]{3}\b`)

// CheckDiagnostic rejects a user error without a registered matching exit code.
func CheckDiagnostic(exit int, output string) error {
	if exit < 2 {
		return nil
	}
	for _, name := range codePattern.FindAllString(output, -1) {
		if entry, ok := diag.Lookup(name); ok && entry.Code.ExitCode() == exit {
			return nil
		}
	}
	return fmt.Errorf("exit %d has no registered diagnostic", exit)
}

func scanVocabulary(root string) map[string][]string {
	words := engine.Vocabulary()
	findings := CheckVocabulary(words)
	for _, dir := range []string{"examples", "e2e"} {
		paths, err := filepath.Glob(filepath.Join(root, dir, "*.kago.yaml"))
		if err != nil {
			findings["K011"] = append(findings["K011"], err.Error())
			continue
		}
		var sources [][]byte
		for _, path := range paths {
			// #nosec G304 -- The glob enumerates repository spec fixtures.
			data, err := os.ReadFile(path)
			if err != nil {
				findings["K011"] = append(findings["K011"], err.Error())
				continue
			}
			sources = append(sources, data)
			spec, err := engine.Parse(path, data)
			if err == nil {
				err = CheckFormat(spec, engine.Format)
			}
			if err != nil {
				findings["K013"] = append(findings["K013"], err.Error())
			}
		}
		for _, key := range CheckCoverage(words, sources) {
			findings["K011"] = append(findings["K011"], dir+": missing "+key)
		}
	}
	// #nosec G304 -- This generated reference is inside the repository being checked.
	data, err := os.ReadFile(filepath.Join(root, "schema/vocabulary.txt"))
	if err == nil {
		err = CheckGolden(engine.VocabularyReference(), data)
	}
	if err != nil {
		findings["K012"] = append(findings["K012"], err.Error())
	}
	var output bytes.Buffer
	exit := cli.Run(context.Background(), []string{"unknown"}, &output, &output)
	if err := CheckDiagnostic(exit, output.String()); err != nil {
		findings["K008"] = append(findings["K008"], err.Error())
	}
	contracts := filepath.Join(root, "e2e/atago")
	// #nosec G304 -- The path selects the repository's atago contract fixture.
	data, err = os.ReadFile(filepath.Join(contracts, "cli.atago.yaml"))
	if err == nil {
		err = CheckSpecDiagnostics(data, os.DirFS(contracts))
	}
	if err != nil {
		findings["K008"] = append(findings["K008"], err.Error())
	}
	return findings
}

func typeMatches(kind string, typ reflect.Type) bool {
	if strings.HasSuffix(kind, "[]") {
		return typ.Kind() == reflect.Slice && typeMatches(strings.TrimSuffix(kind, "[]"), typ.Elem())
	}
	switch kind {
	case "metric_name", "string", "duration", "version", "button", "window":
		return typ.Kind() == reflect.String
	case "boolean", "true":
		return typ.Kind() == reflect.Bool
	case "integer", "channel", "count":
		return typ.Kind() == reflect.Int
	case "number", "percentage":
		return typ.Kind() == reflect.Float64
	case "strings":
		return typ.Kind() == reflect.Map && typ.Key().Kind() == reflect.String && typ.Elem().Kind() == reflect.String
	case "point", "drag", "wheel":
		return typ == reflect.TypeFor[[]int]()
	case "rectangles":
		return typ == reflect.TypeFor[[][]int]()
	default:
		return typ.Kind() == reflect.Struct && typ.Name() == kind
	}
}

func checkBindings(w engine.Word, types map[string]reflect.Type) []string {
	var issues []string
	var valueType reflect.Type
	if w.Meaning == "" || w.Kind == "" || len(w.Bindings) == 0 {
		issues = append(issues, "incomplete word "+w.Key)
	}
	for scope, name := range w.Bindings {
		typ := types[scope]
		if typ == nil {
			issues = append(issues, "unknown scope "+scope)
			continue
		}
		field, ok := typ.FieldByName(name)
		if !ok {
			issues = append(issues, "unknown field "+name)
			continue
		}
		ft := field.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if !typeMatches(w.Kind, ft) {
			issues = append(issues, "loader/schema type mismatch for "+w.Key)
		}
		if valueType != nil && valueType != ft {
			issues = append(issues, "conflicting type for "+w.Key)
		}
		valueType = ft
	}
	return issues
}

// CheckSpecDiagnostics requires an atago exit-two assertion and source snapshot for every spec code.
func CheckSpecDiagnostics(data []byte, snapshots fs.FS) error {
	var suite struct {
		Scenarios []struct {
			Steps []struct {
				Assert struct {
					Exit   int `yaml:"exit_code"`
					Stderr struct {
						Snapshot string `yaml:"snapshot"`
					} `yaml:"stderr"`
				} `yaml:"assert"`
			} `yaml:"steps"`
		} `yaml:"scenarios"`
	}
	if err := yaml.Unmarshal(data, &suite); err != nil {
		return err
	}
	seen := map[string]bool{}
	location := regexp.MustCompile(`^KGO2[0-9]{3}: [^\n]+:[1-9][0-9]*:`)
	for _, scenario := range suite.Scenarios {
		for _, step := range scenario.Steps {
			if step.Assert.Exit != 2 {
				continue
			}
			data, err := fs.ReadFile(snapshots, step.Assert.Stderr.Snapshot)
			if err != nil {
				return err
			}
			if !location.Match(data) || CheckDiagnostic(2, string(data)) != nil {
				return fmt.Errorf("spec diagnostic snapshot lacks a registered code and source line")
			}
			seen[codePattern.FindString(string(data))] = true
		}
	}
	for _, entry := range diag.All() {
		if entry.Code.ExitCode() == 2 && !seen[entry.Code.String()] {
			return fmt.Errorf("missing atago spec contract for %s", entry.Code)
		}
	}
	return nil
}

// CheckFormat rejects formatters that change the spec or fail to reach a fixed point.
func CheckFormat(spec *engine.Spec, format func(*engine.Spec) ([]byte, error)) error {
	data, err := format(spec)
	if err != nil {
		return err
	}
	again, err := engine.Parse(spec.Path, data)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(spec, again) {
		return fmt.Errorf("format changed spec %s", spec.Path)
	}
	fixed, err := format(again)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, fixed) {
		return fmt.Errorf("format is not a fixed point for %s", spec.Path)
	}
	return nil
}
