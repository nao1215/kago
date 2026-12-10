package hygiene

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/nao1215/kago/internal/spec"

	"github.com/nao1215/kago/internal/cli"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
)

// synonyms lists spellings of one concept. path and file are not a group:
// atago names a fixture's destination path and a ready probe's file, and kago
// keeps both of atago's spellings.
var synonyms = [][]string{{"timeout", "deadline", "limit"}, {"wait", "pause", "sleep"}, {"mask", "masks", "ignore", "exclude"}, {"threshold", "tolerance"}, {"size", "dimensions"}, {"name", "id"}, {"equals", "is", "match"}}

// CheckVocabulary rejects duplicate spellings, conflicting scope contracts and kinds outside the kind table.
func CheckVocabulary(words []spec.Word, kinds []spec.Kind) map[string][]string {
	findings := map[string][]string{}
	seen := map[string]bool{}
	table := map[string]spec.Kind{}
	for _, k := range kinds {
		table[k.Name] = k
	}
	types := scopeTypes(kinds)
	used := map[string]bool{}
	normalize := func(key string) string {
		return strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(key))
	}
	for _, w := range words {
		key := normalize(w.Key)
		if seen[key] {
			findings["K009"] = append(findings["K009"], "duplicate key "+key)
		}
		seen[key] = true
		used[w.Kind] = true
		if issues := checkBindings(w, types, table); len(issues) > 0 {
			findings["K010"] = append(findings["K010"], issues...)
		}
	}
	for _, k := range kinds {
		if !used[k.Name] {
			findings["K010"] = append(findings["K010"], "kind "+k.Name+" is not used by any key")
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

// singleValues lists keys whose kind accepts one value, and why.
var singleValues = map[string]string{
	"version": "the schema version gains a value with each new version",
	"pixels":  "pixels selects the visual condition beside file and screen, and its value names the predicate, so stable_for only says how long it holds",
}

// CheckSingleValue rejects a key whose schema accepts exactly one value, a
// const or a one-element enum: a condition is chosen by a key, not by a flag
// that can only be true.
func CheckSingleValue(schema []byte, allowed map[string]string) []string {
	var doc struct {
		Defs map[string]struct {
			Properties map[string]map[string]any `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(schema, &doc); err != nil {
		return []string{err.Error()}
	}
	var issues []string
	for scope, def := range doc.Defs {
		for key, shape := range def.Properties {
			enum, isList := shape["enum"].([]any)
			if _, single := shape["const"]; (single || isList && len(enum) == 1) && allowed[key] == "" {
				issues = append(issues, fmt.Sprintf("%s.%s accepts a single value", scope, key))
			}
		}
	}
	sort.Strings(issues)
	return issues
}

// uncheckedKinds lists the value kinds decoding checks by YAML type alone, and why that is enough.
var uncheckedKinds = map[string]string{
	"string":    "free text: typed text, file content, equals and commands; command is checked with shell in validateApp",
	"strings":   "environment values are free text",
	"boolean":   "the decoder accepts only YAML booleans",
	"duration":  "the decoder parses every duration with parseDuration",
	"spec_file": "the source must exist where the spec is loaded, so Load checks it beside the spec, not the kind",
}

// CheckCheckedKinds rejects a value kind without a check unless it is listed
// as free text with a reason, so no unchecked value reaches a driver. Object
// kinds are checked key by key.
func CheckCheckedKinds(kinds []spec.Kind, allowed map[string]string) []string {
	var issues []string
	for _, k := range kinds {
		if k.Checked || objectKind(k) {
			if allowed[k.Name] != "" {
				issues = append(issues, "kind "+k.Name+" is checked; remove it from the unchecked list")
			}
			continue
		}
		if strings.TrimSpace(allowed[k.Name]) == "" {
			issues = append(issues, "kind "+k.Name+" has no check; add one to the kind table or list it with a reason")
		}
	}
	sort.Strings(issues)
	return issues
}

// CheckDefaults requires every default to belong to a key the vocabulary binds
// in that scope, so renaming a key cannot silently drop its schema default.
func CheckDefaults(words []spec.Word, defaults map[string]map[string]any) []string {
	var issues []string
	for scope, keys := range defaults {
		for key := range keys {
			bound := false
			for _, w := range words {
				bound = bound || w.Key == key && w.Bindings[scope] != ""
			}
			if !bound {
				issues = append(issues, fmt.Sprintf("default %s.%s has no vocabulary binding", scope, key))
			}
		}
	}
	sort.Strings(issues)
	return issues
}

// CheckCoverage requires every key to occur in the supplied spec collection.
func CheckCoverage(words []spec.Word, sources [][]byte) []string {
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
func collectWords(node ast.Node, scope string, words []spec.Word, used map[string]bool) {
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

// CheckGolden compares a generated file with the reviewed copy.
func CheckGolden(want, got []byte) error {
	if !bytes.Equal(want, got) {
		return fmt.Errorf("generated vocabulary drifted; run go tool kagodev generate and review the diff")
	}
	return nil
}

// checkGenerated compares schema/vocabulary.txt and schema/kago.schema.json
// with the engine's output, and requires schema/since.json to hold exactly
// their keys and the registered diagnostics.
func checkGenerated(root string) error {
	schema, err := spec.JSONSchema()
	if err != nil {
		return err
	}
	for name, want := range map[string][]byte{"schema/vocabulary.txt": spec.VocabularyReference(), "schema/kago.schema.json": schema} {
		// #nosec G304 -- The generated references are inside the repository being checked.
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return err
		}
		if err := CheckGolden(want, got); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	vocabulary, catalog, err := CurrentSinceSources()
	if err != nil {
		return err
	}
	// #nosec G304 -- The release record is inside the repository being checked.
	since, err := os.ReadFile(filepath.Join(root, SincePath))
	if err != nil {
		return err
	}
	if issues := CheckSince(since, vocabulary, catalog); len(issues) > 0 {
		return errors.New(strings.Join(issues, "\n"))
	}
	return nil
}

// acronyms spell a key word in capitals inside Go names.
var acronyms = map[string]string{"rss": "RSS"}

// camel is the Go name of a key: each underscore-separated word capitalized.
func camel(key string) string {
	var b strings.Builder
	for _, part := range strings.Split(key, "_") {
		if a, ok := acronyms[part]; ok {
			b.WriteString(a)
			continue
		}
		if part != "" {
			b.WriteString(strings.ToUpper(part[:1]) + part[1:])
		}
	}
	return b.String()
}

// objectKind reports a kind holding an object or a list of objects, which are
// checked key by key; a list of coordinates holds scalars.
func objectKind(k spec.Kind) bool {
	t := k.Type
	if t != nil && t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	return t != nil && t.Kind() == reflect.Struct && t != reflect.TypeFor[spec.Coordinate]() && (k.JSON == "object" || k.JSON == "array")
}

// CheckNames requires every bound field to be named after its key, and every
// object kind after the key holding it: Settling for settling, Fixture[] for fixtures.
func CheckNames(words []spec.Word, kinds []spec.Kind) []string {
	objects := map[string]bool{}
	for _, k := range kinds {
		objects[k.Name] = objectKind(k)
	}
	var issues []string
	for _, w := range words {
		for scope, field := range w.Bindings {
			if field != camel(w.Key) {
				issues = append(issues, fmt.Sprintf("%s.%s binds key %s; name the field %s", scope, field, w.Key, camel(w.Key)))
			}
		}
		if !objects[w.Kind] {
			continue
		}
		want := camel(w.Key)
		if elem, ok := strings.CutSuffix(w.Kind, "[]"); ok {
			want = strings.TrimSuffix(want, "s")
			if elem != want {
				issues = append(issues, fmt.Sprintf("kind %s is held by %s; name it %s[]", w.Kind, w.Key, want))
			}
			continue
		}
		if w.Kind != want {
			issues = append(issues, fmt.Sprintf("kind %s is held by %s; name it %s", w.Kind, w.Key, want))
		}
	}
	sort.Strings(issues)
	return issues
}

// CheckReportKeys requires a bound field's JSON tag to equal its key, and every
// bound field of a serialized type (one with any JSON tag) to carry one.
func CheckReportKeys(words []spec.Word, types map[string]reflect.Type) []string {
	var issues []string
	for _, w := range words {
		for scope, name := range w.Bindings {
			typ := types[scope]
			if typ == nil {
				continue
			}
			field, ok := typ.FieldByName(name)
			if !ok {
				continue
			}
			tag, tagged := field.Tag.Lookup("json")
			tag, _, _ = strings.Cut(tag, ",")
			if tagged && tag != w.Key {
				issues = append(issues, fmt.Sprintf("%s.%s is serialized as %q, not %q", scope, name, tag, w.Key))
			}
			if !tagged && serialized(typ) {
				issues = append(issues, fmt.Sprintf("%s.%s lacks the JSON tag %q", scope, name, w.Key))
			}
		}
	}
	sort.Strings(issues)
	return issues
}

func serialized(typ reflect.Type) bool {
	for i := range typ.NumField() {
		if _, ok := typ.Field(i).Tag.Lookup("json"); ok {
			return true
		}
	}
	return false
}

func scanVocabulary(root string) map[string][]string {
	words := spec.Vocabulary()
	findings := CheckVocabulary(words, spec.Kinds())
	schema, err := spec.JSONSchema()
	single := []string{fmt.Sprint(err)}
	if err == nil {
		single = CheckSingleValue(schema, singleValues)
	}
	if len(single) > 0 {
		findings["K010"] = append(findings["K010"], single...)
	}
	if issues := CheckDefaults(words, spec.Defaults()); len(issues) > 0 {
		findings["K017"] = issues
	}
	if issues := CheckCheckedKinds(spec.Kinds(), uncheckedKinds); len(issues) > 0 {
		findings["K029"] = issues
	}
	if issues := append(CheckBindingEquivalence(words, spec.Kinds(), spec.Parse), CheckResolve(words, spec.Kinds(), spec.Parse)...); len(issues) > 0 {
		findings["K016"] = issues
	}
	checkE2ESpecs(root, words, findings)
	if issues := append(CheckReportKeys(words, scopeTypes(spec.Kinds())), CheckNames(words, spec.Kinds())...); len(issues) > 0 {
		findings["K021"] = issues
	}
	if err := checkGenerated(root); err != nil {
		findings["K012"] = append(findings["K012"], err.Error())
	}
	var output bytes.Buffer
	exit := cli.Run(context.Background(), []string{"unknown"}, &output, &output)
	if err := CheckDiagnostic(exit, output.String()); err != nil {
		findings["K008"] = append(findings["K008"], err.Error())
	}
	if err := checkDiagnosticFile(root); err != nil {
		findings["K008"] = append(findings["K008"], err.Error())
	}
	contracts := filepath.Join(root, "e2e/atago")
	// #nosec G304 -- The path selects the repository's atago contract fixture.
	data, err := os.ReadFile(filepath.Join(contracts, "cli.atago.yaml"))
	if err == nil {
		err = CheckSpecDiagnostics(data, os.DirFS(contracts))
	}
	if err != nil {
		findings["K008"] = append(findings["K008"], err.Error())
	}
	return findings
}

// scopeTypes maps every object scope to its Go type: the root spec and each struct kind.
func scopeTypes(kinds []spec.Kind) map[string]reflect.Type {
	types := map[string]reflect.Type{"Spec": reflect.TypeFor[spec.Spec]()}
	for _, k := range kinds {
		t := k.Type
		if t.Kind() == reflect.Slice {
			t = t.Elem()
		}
		if t.Kind() == reflect.Struct {
			types[t.Name()] = t
		}
	}
	return types
}

func checkBindings(w spec.Word, types map[string]reflect.Type, kinds map[string]spec.Kind) []string {
	var issues []string
	if w.Meaning == "" || w.Kind == "" || len(w.Bindings) == 0 {
		issues = append(issues, "incomplete word "+w.Key)
	}
	k, ok := kinds[w.Kind]
	if !ok {
		issues = append(issues, "kind "+w.Kind+" of "+w.Key+" is missing from the kind table")
	}
	for scope, name := range w.Bindings {
		typ := types[scope]
		if typ == nil {
			issues = append(issues, "unknown scope "+scope)
			continue
		}
		field, found := typ.FieldByName(name)
		if !found {
			issues = append(issues, "unknown field "+name)
			continue
		}
		ft := field.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ok && ft != k.Type {
			issues = append(issues, "loader/schema type mismatch for "+w.Key+" in "+scope)
		}
	}
	return issues
}

// CheckFormat rejects formatters that change the spec or fail to reach a fixed point.
func CheckFormat(suite *spec.Spec, format func(*spec.Spec) ([]byte, error)) error {
	data, err := format(suite)
	if err != nil {
		return err
	}
	again, err := spec.Parse(suite.Path, data)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(suite, again) {
		return fmt.Errorf("format changed spec %s", suite.Path)
	}
	fixed, err := format(again)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, fixed) {
		return fmt.Errorf("format is not a fixed point for %s", suite.Path)
	}
	return nil
}

// checkE2ESpecs reports E2E specs that do not reach a formatting fixed point
// (K013) and vocabulary keys no E2E spec exercises (K011).
func checkE2ESpecs(root string, words []spec.Word, findings map[string][]string) {
	paths, err := filepath.Glob(filepath.Join(root, "e2e", "*.kago.yaml"))
	if err != nil {
		findings["K011"] = append(findings["K011"], err.Error())
		return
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
		suite, err := spec.Parse(path, data)
		if err == nil {
			err = CheckFormat(suite, spec.Format)
		}
		if err != nil {
			findings["K013"] = append(findings["K013"], err.Error())
		}
	}
	for _, key := range CheckCoverage(words, sources) {
		findings["K011"] = append(findings["K011"], "e2e: missing "+key)
	}
}
