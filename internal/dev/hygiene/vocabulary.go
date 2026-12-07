package hygiene

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/nao1215/kago/internal/spec"

	"github.com/nao1215/kago/internal/cli"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/nao1215/kago/internal/diag"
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
var singleValues = map[string]string{"version": "the schema version gains a value with each new version"}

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
			enum, _ := shape["enum"].([]any)
			if _, single := shape["const"]; (single || len(enum) == 1) && allowed[key] == "" {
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
	"duration":  "the decoder parses every duration with ParseDuration",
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

// checkGenerated compares schema/vocabulary.txt and schema/kago.schema.json with the engine's output.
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

// objectKind reports a kind holding an object or a list of objects, which are checked key by key.
func objectKind(k spec.Kind) bool {
	t := k.Type
	if t != nil && t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	return t != nil && t.Kind() == reflect.Struct && (k.JSON == "object" || k.JSON == "array")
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

var codePattern = regexp.MustCompile(`\bKGO[2-5][0-9]{3}\b`)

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
			suite, err := spec.Parse(path, data)
			if err == nil {
				err = CheckFormat(suite, spec.Format)
			}
			if err != nil {
				findings["K013"] = append(findings["K013"], err.Error())
			}
		}
		for _, key := range CheckCoverage(words, sources) {
			findings["K011"] = append(findings["K011"], dir+": missing "+key)
		}
	}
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

// pairs is an ordered YAML flow mapping of keys to literal values.
type pairs [][2]string

func (p pairs) set(key, value string) pairs {
	out := pairs{}
	for _, kv := range p {
		if kv[0] != key {
			out = append(out, kv)
		}
	}
	return append(out, [2]string{key, value})
}

func (p pairs) String() string {
	items := make([]string, len(p))
	for i, kv := range p {
		items[i] = kv[0] + ": " + kv[1]
	}
	return "{" + strings.Join(items, ", ") + "}"
}

// bindingTemplate is a minimal spec whose fields satisfy every cross-field rule.
type bindingTemplate struct {
	top, app, scenario pairs
	step               string
}

// locator returns the decoded value of the scope a binding sample was written in.
type locator func(*spec.Spec) reflect.Value

// firstStep is the first step of the template's only scenario.
func firstStep(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.Scenarios[0].Steps[0]).Elem() }

// bindingScopes writes key: value into one scope of the template and returns where that scope decodes to.
var bindingScopes = map[string]func(t *bindingTemplate, key, value string) locator{
	"Spec": func(t *bindingTemplate, key, value string) locator {
		t.top = t.top.set(key, value)
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(s).Elem() }
	},
	"Suite": func(t *bindingTemplate, key, value string) locator {
		t.top = t.top.set("suite", pairs{{"name", "s"}}.set(key, value).String())
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.Suite).Elem() }
	},
	"App": func(t *bindingTemplate, key, value string) locator {
		t.app = t.app.set(key, value)
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.App).Elem() }
	},
	"Ready": func(t *bindingTemplate, key, value string) locator {
		t.app = t.app.set("ready", pairs{{"file", "ready"}, {"timeout", "1h"}, {"stable_for", "1ns"}}.set(key, value).String())
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(s.App.Ready).Elem() }
	},
	"Quit": func(t *bindingTemplate, key, value string) locator {
		t.app = t.app.set("quit", pairs{{"file", "quit"}}.set(key, value).String())
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(s.App.Quit).Elem() }
	},
	"Fixture": func(t *bindingTemplate, key, value string) locator {
		t.app = t.app.set("fixtures", "["+pairs{{"path", "a"}}.set(key, value).String()+"]")
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.App.Fixtures[0]).Elem() }
	},
	"Settling": func(t *bindingTemplate, key, value string) locator {
		t.top = t.top.set("settling", pairs{{"timeout", "1h"}, {"stable_for", "1ns"}}.set(key, value).String())
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.Settling).Elem() }
	},
	"Threshold": func(t *bindingTemplate, key, value string) locator {
		t.top = t.top.set("threshold", pairs{}.set(key, value).String())
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.Threshold).Elem() }
	},
	"Scenario": func(t *bindingTemplate, key, value string) locator {
		t.scenario = t.scenario.set(key, value)
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.Scenarios[0]).Elem() }
	},
	"Step": func(t *bindingTemplate, key, value string) locator {
		// The settling deadline bounds a step's stable_for, as the other scopes' templates bound theirs.
		t.top = t.top.set("settling", pairs{{"timeout", "1h"}, {"stable_for", "1ns"}}.String())
		t.step = pairs{{"click", "[1, 1]"}}.set(key, value).String()
		return firstStep
	},
	"RSSGrowth": func(t *bindingTemplate, key, value string) locator {
		t.scenario = t.scenario.set("assert", pairs{{"rss_growth", pairs{{"at_most", "1.5"}}.set(key, value).String()}}.String())
		t.step = pairs{{"repeat", pairs{{"count", "2"}, {"steps", "[" + pairs{{"key", "x"}, {"measure", value}}.String() + "]"}}.String()}}.String()
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(s.Scenarios[0].Assert.RSSGrowth).Elem() }
	},
	"Repeat": func(t *bindingTemplate, key, value string) locator {
		t.step = pairs{{"repeat", pairs{{"count", "1"}, {"steps", "[{key: x}]"}}.set(key, value).String()}}.String()
		return func(s *spec.Spec) reflect.Value { return firstStep(s).FieldByName("Repeat").Elem() }
	},
	"Wait": func(t *bindingTemplate, key, value string) locator {
		wait := pairs{{"stable_for", "1ns"}, {"timeout", "1h"}}
		if key == "equals" {
			wait = wait.set("file", "ready")
		}
		t.step = pairs{{"wait", wait.set(key, value).String()}}.String()
		return func(s *spec.Spec) reflect.Value { return firstStep(s).FieldByName("Wait").Elem() }
	},
	"Shot": func(t *bindingTemplate, key, value string) locator {
		t.step = pairs{{"shot", pairs{{"name", "initial"}}.set(key, value).String()}}.String()
		return func(s *spec.Spec) reflect.Value { return firstStep(s).FieldByName("Shot").Elem() }
	},
}

// bindingSpec writes key: value in one scope of a minimal spec whose other
// fields satisfy every cross-field rule, and returns where the scope decodes to.
func bindingSpec(scope, key, value string) (string, func(*spec.Spec) reflect.Value, bool) {
	write, ok := bindingScopes[scope]
	if !ok {
		return "", nil, false
	}
	t := bindingTemplate{top: pairs{{"version", "'1'"}}, app: pairs{{"command", "app"}, {"size", "[320, 240]"}}, scenario: pairs{{"name", "s"}}, step: pairs{{"key", "x"}}.String()}
	locate := write(&t, key, value)
	if !t.scenario.has("steps") {
		t.scenario = t.scenario.set("steps", "["+t.step+"]")
	}
	if !t.top.has("app") {
		t.top = t.top.set("app", t.app.String())
	}
	if !t.top.has("scenarios") {
		t.top = t.top.set("scenarios", "["+t.scenario.String()+"]")
	}
	return t.top.String(), locate, true
}

// has reports whether the pairs set key.
func (p pairs) has(key string) bool {
	for _, kv := range p {
		if kv[0] == key {
			return true
		}
	}
	return false
}

// CheckBindingEquivalence parses every boundary sample of a reused key's kind in
// each scope binding it; acceptance and the decoded value must agree across scopes.
func CheckBindingEquivalence(words []spec.Word, kinds []spec.Kind, parse func(string, []byte) (*spec.Spec, error)) []string {
	samples := map[string][]string{}
	for _, k := range kinds {
		samples[k.Name] = k.Samples
	}
	var issues []string
	for _, w := range words {
		if len(w.Bindings) < 2 {
			continue
		}
		if len(samples[w.Kind]) == 0 {
			issues = append(issues, fmt.Sprintf("%s: kind %s has no boundary samples", w.Key, w.Kind))
			continue
		}
		scopes := make([]string, 0, len(w.Bindings))
		for scope := range w.Bindings {
			scopes = append(scopes, scope)
		}
		sort.Strings(scopes)
		for _, sample := range samples[w.Kind] {
			if issue := compareBindings(w, scopes, sample, parse); issue != "" {
				issues = append(issues, issue)
			}
		}
	}
	return issues
}

// sampleWorkdir stands for the scenario workdir when path samples are resolved.
const sampleWorkdir = "/kago-sample-workdir"

// CheckResolve requires every path sample a scope accepts while parsing to
// resolve at run time with its kind's resolver, so parsing never accepts a
// path that running must refuse.
func CheckResolve(words []spec.Word, kinds []spec.Kind, parse func(string, []byte) (*spec.Spec, error)) []string {
	table := map[string]spec.Kind{}
	for _, k := range kinds {
		table[k.Name] = k
	}
	var issues []string
	for _, w := range words {
		k := table[w.Kind]
		if k.Resolve == nil {
			continue
		}
		for scope, field := range w.Bindings {
			for _, sample := range k.Samples {
				source, locate, ok := bindingSpec(scope, w.Key, sample)
				if !ok {
					issues = append(issues, fmt.Sprintf("%s: no binding template for scope %s", w.Key, scope))
					continue
				}
				suite, err := parse("binding.kago.yaml", []byte(source))
				if err != nil {
					continue
				}
				value := strings.ReplaceAll(locate(suite).FieldByName(field).String(), "${workdir}", sampleWorkdir)
				if _, err := k.Resolve(sampleWorkdir, value); err != nil {
					issues = append(issues, fmt.Sprintf("%s.%s accepts %s while parsing, but running refuses it: %v", scope, w.Key, sample, err))
				}
			}
		}
	}
	sort.Strings(issues)
	return issues
}

func compareBindings(w spec.Word, scopes []string, sample string, parse func(string, []byte) (*spec.Spec, error)) string {
	type outcome struct {
		accepted bool
		value    any
	}
	var first outcome
	for i, scope := range scopes {
		source, locate, ok := bindingSpec(scope, w.Key, sample)
		if !ok {
			return fmt.Sprintf("%s: no binding template for scope %s", w.Key, scope)
		}
		var got outcome
		if suite, err := parse("binding.kago.yaml", []byte(source)); err == nil {
			field := locate(suite).FieldByName(w.Bindings[scope])
			if field.Kind() == reflect.Pointer && !field.IsNil() {
				field = field.Elem()
			}
			got = outcome{true, field.Interface()}
		}
		if i == 0 {
			first = got
			continue
		}
		if got.accepted != first.accepted || !reflect.DeepEqual(got.value, first.value) {
			return fmt.Sprintf("%s: value %s is accepted=%t in %s but accepted=%t in %s", w.Key, sample, first.accepted, scopes[0], got.accepted, scope)
		}
	}
	return ""
}
