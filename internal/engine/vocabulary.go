package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/nao1215/kago/internal/driver"
)

// Word declares one spelling, type and meaning across all of its allowed scopes.
type Word struct {
	// Key is the only accepted YAML spelling.
	Key string
	// Bindings maps object names to implementation fields.
	Bindings map[string]string
	// Kind names the value contract in the kind table.
	Kind string
	// Meaning describes the same behavior in every scope.
	Meaning string
	// Required lists scopes in which the key must occur.
	Required []string
	// Choice lists scopes in which the key is one of mutually exclusive actions or conditions.
	Choice []string
}

var step, wait = []string{"Step"}, []string{"Wait"}

var vocabulary = []Word{
	{"version", map[string]string{"Spec": "Version"}, "version", "Schema version, currently 1.", []string{"Spec"}, nil},
	{"suite", map[string]string{"Spec": "Suite"}, "Suite", "Suite report label.", nil, nil},
	{"app", map[string]string{"Spec": "App", "Scenario": "App"}, "App", "Application launch configuration.", nil, nil},
	{"settling", map[string]string{"Spec": "Stable", "Scenario": "Stable"}, "Stability", "Automatic visual settling after launch and input.", nil, nil},
	{"threshold", map[string]string{"Spec": "Compare", "Shot": "Threshold"}, "Threshold", "Allowed channel delta and changed-pixel percentage.", nil, nil},
	{"scenarios", map[string]string{"Spec": "Scenarios"}, "Scenario[]", "Isolated scenarios to execute.", []string{"Spec"}, nil},
	{"name", map[string]string{"Suite": "Name", "Scenario": "Name", "Shot": "Name"}, "identifier", "Filesystem-safe identifier that labels the object.", []string{"Scenario", "Shot", "Suite"}, nil},
	{"command", map[string]string{"App": "Command"}, "string", "Executable to launch without a shell.", []string{"App"}, nil},
	{"args", map[string]string{"App": "Args"}, "string[]", "Literal application arguments.", nil, nil},
	{"env", map[string]string{"App": "Env"}, "strings", "Application environment overrides.", nil, nil},
	{"cwd", map[string]string{"App": "Cwd"}, "string", "Application working directory, relative to the spec.", nil, nil},
	{"window_title", map[string]string{"App": "WindowTitle"}, "regexp", "Go regular expression filtering eligible initial or replacement subject titles. Omission accepts any title; focus changes never replace a live subject.", nil, nil},
	{"size", map[string]string{"App": "Size"}, "size", "Logical client width and height.", []string{"App"}, nil},
	{"signal", map[string]string{"App": "Ready"}, "Signal", "Application readiness file contract.", nil, nil},
	{"copy_files", map[string]string{"App": "CopyFiles"}, "work_files", "Work destinations mapped to source filenames.", nil, nil},
	{"files", map[string]string{"App": "Files"}, "work_files", "Work destinations mapped to text contents.", nil, nil},
	{"file", map[string]string{"Signal": "File"}, "string", "Signal filename, relative to the application working directory.", []string{"Signal"}, nil},
	{"value", map[string]string{"Signal": "Value"}, "string", "Expected signal content after trimming whitespace.", []string{"Signal"}, nil},
	{"timeout", map[string]string{"App": "Timeout", "Signal": "Timeout", "Stability": "Timeout", "Wait": "Timeout"}, "duration", "Maximum time allowed for the condition or each driver operation; does not limit the application lifetime.", nil, nil},
	{"stable_for", map[string]string{"Signal": "StableFor", "Stability": "StableFor", "Wait": "StableFor"}, "duration", "How long the observed state must hold without interruption: the signal's value, or the unmasked pixels.", nil, wait},
	{"after_input", map[string]string{"Stability": "AfterInput", "Step": "AfterInput"}, "boolean", "Whether input is followed by automatic settling.", nil, nil},
	{"masks", map[string]string{"Stability": "Masks", "Wait": "Masks", "Shot": "Masks"}, "rectangles", "Client rectangles excluded from visual changes.", nil, nil},
	{"channel", map[string]string{"Threshold": "Channel"}, "channel", "Largest permitted RGB channel delta, 0 through 255.", nil, nil},
	{"percent", map[string]string{"Threshold": "Percent"}, "percentage", "Largest permitted changed-pixel percentage, 0 through 100.", nil, nil},
	{"steps", map[string]string{"Scenario": "Steps", "Repeat": "Steps"}, "Step[]", "Ordered scenario actions.", []string{"Scenario", "Repeat"}, nil},
	{"window", map[string]string{"Step": "Window"}, "window", "Step-local subject or active client for input, waits and capture; omission selects the launch subject, replaced only after destruction. Active waits up to app.timeout for the window manager to report an active application client other than the subject; it is not resized, and its shots have its own size, flattened onto opaque black like every capture. A destroyed explicit target returns to the subject.", nil, nil},
	{"measure", map[string]string{"Step": "Measure"}, "metric_name", "Scenario-local metric label without the scenario prefix; completion uses the following condition wait or automatic settling.", nil, nil},
	{"repeat", map[string]string{"Step": "Repeat"}, "Repeat", "Repeated action sequence.", nil, step},
	{"assert", map[string]string{"Scenario": "Assert"}, "Assert", "Machine-independent assertions checked after the steps.", nil, nil},
	{"rss_growth", map[string]string{"Assert": "RSSGrowth"}, "RSSGrowth", "Relative resident memory growth between repeated samples.", []string{"Assert"}, nil},
	{"after", map[string]string{"RSSGrowth": "After"}, "metric_name", "Repeated measurement whose first and last RSS samples are compared.", []string{"RSSGrowth"}, nil},
	{"at_most", map[string]string{"RSSGrowth": "AtMost"}, "ratio", "Maximum last-to-first resident memory ratio.", []string{"RSSGrowth"}, nil},
	{"key", map[string]string{"Step": "Key"}, "chord", "Named key or chord to send, keys joined with '-' as in atago (ctrl-a, ctrl-shift-n, f10).", nil, step},
	{"type", map[string]string{"Step": "Type"}, "string", "Literal text to type.", nil, step},
	{"click", map[string]string{"Step": "Click"}, "point", "Client position to click.", nil, step},
	{"button", map[string]string{"Step": "Button"}, "button", "Click button: left, right or middle.", nil, nil},
	{"times", map[string]string{"Step": "Times"}, "clicks", "Presses the click button this many times as one click sequence: 1, or 2 for a double click.", nil, nil},
	{"count", map[string]string{"Repeat": "Count"}, "iterations", "Number of times the repeated steps run, 1 through 1000.", []string{"Repeat"}, nil},
	{"move", map[string]string{"Step": "Move"}, "point", "Client position to move the pointer to.", nil, step},
	{"drag", map[string]string{"Step": "Drag"}, "drag", "Client start and end coordinates [x1,y1,x2,y2].", nil, step},
	{"wheel", map[string]string{"Step": "Wheel"}, "wheel", "Client coordinates and signed wheel notches [x,y,notches].", nil, step},
	{"mods", map[string]string{"Step": "Mods"}, "string[]", "Modifier keys held during the input action.", nil, nil},
	{"wait", map[string]string{"Step": "Wait"}, "Wait", "One waiting condition.", nil, step},
	{"allow_blank", map[string]string{"Shot": "AllowBlank"}, "boolean", "Explicitly permit a uniform checkpoint or an entirely transparent approved image; ignores masks when checking for blank frames.", nil, nil},
	{"shot", map[string]string{"Step": "Shot"}, "Shot", "Approved image comparison or update.", nil, step},
	{"delay", map[string]string{"Wait": "Delay"}, "duration", "Fixed wait, for when no observable condition exists.", nil, wait},
	{"ready", map[string]string{"Wait": "Ready"}, "true", "Wait for the configured application signal.", nil, wait},
	{"screen", map[string]string{"Wait": "Screen"}, "identifier", "Approved image name to wait for.", nil, wait},
}

// Vocabulary returns an independent copy of the authoritative key definitions.
func Vocabulary() []Word {
	out := make([]Word, len(vocabulary))
	for i, w := range vocabulary {
		out[i] = w
		out[i].Required = append([]string(nil), w.Required...)
		out[i].Choice = append([]string(nil), w.Choice...)
		out[i].Bindings = map[string]string{}
		for scope, field := range w.Bindings {
			out[i].Bindings[scope] = field
		}
	}
	return out
}
func in(scopes []string, scope string) bool {
	for _, s := range scopes {
		if s == scope {
			return true
		}
	}
	return false
}
func scopeWords(scope string) []Word {
	var words []Word
	for _, w := range vocabulary {
		if w.Bindings[scope] != "" {
			words = append(words, w)
		}
	}
	return words
}
func shorthand(scope string) *Word {
	allowed := false
	for _, w := range vocabulary {
		if w.Kind == scope && w.Bindings["Step"] != "" {
			allowed = true
		}
	}
	if !allowed {
		return nil
	}
	var field *Word
	for _, w := range scopeWords(scope) {
		if in(w.Required, scope) {
			if field != nil {
				return nil
			}
			copyWord := w
			field = &copyWord
		}
	}
	return field
}
func nodeError(node ast.Node, format string, args ...any) error {
	return fmt.Errorf("%d: %s", node.GetToken().Position.Line, fmt.Sprintf(format, args...))
}
func decodeNode(node ast.Node, dst reflect.Value) error {
	if dst.Kind() == reflect.Pointer {
		dst.Set(reflect.New(dst.Type().Elem()))
		return decodeNode(node, dst.Elem())
	}
	if dst.Type() == durationType {
		var text string
		if err := decodeScalar(node, reflect.ValueOf(&text).Elem()); err != nil {
			return err
		}
		d, err := ParseDuration(text)
		if err != nil {
			return nodeError(node, "%v", err)
		}
		dst.Set(reflect.ValueOf(d))
		return nil
	}
	switch dst.Kind() {
	case reflect.Struct:
		return decodeObject(node, dst)
	case reflect.Slice:
		seq, ok := node.(*ast.SequenceNode)
		if !ok {
			return nodeError(node, "expected sequence")
		}
		dst.Set(reflect.MakeSlice(dst.Type(), len(seq.Values), len(seq.Values)))
		for i, v := range seq.Values {
			if err := decodeNode(v, dst.Index(i)); err != nil {
				return err
			}
		}
		return nil
	case reflect.Map:
		return decodeMap(node, dst)
	default:
		return decodeScalar(node, dst)
	}
}
func decodeObject(node ast.Node, dst reflect.Value) error {
	scope := dst.Type().Name()
	if node.Type() == ast.StringType {
		if word := shorthand(scope); word != nil {
			field := dst.FieldByName(word.Bindings[scope])
			if err := decodeNode(node, field); err != nil {
				return err
			}
			return checkValue(*word, node, field)
		}
	}
	mapping, ok := node.(ast.MapNode)
	if !ok {
		return nodeError(node, "expected %s mapping", scope)
	}
	fields := map[string]Word{}
	for _, w := range scopeWords(scope) {
		fields[w.Key] = w
	}
	seen := map[string]bool{}
	it := mapping.MapRange()
	for it.Next() {
		key, ok := it.Key().(*ast.StringNode)
		if !ok {
			return nodeError(it.Key(), "expected string key")
		}
		word, ok := fields[key.Value]
		if !ok {
			return nodeError(key, "unknown key %q in %s", key.Value, scope)
		}
		if seen[key.Value] {
			return nodeError(key, "duplicate key %q", key.Value)
		}
		seen[key.Value] = true
		field := dst.FieldByName(word.Bindings[scope])
		if err := decodeNode(it.Value(), field); err != nil {
			return err
		}
		if err := checkValue(word, it.Value(), field); err != nil {
			return err
		}
	}
	return checkPresence(node, scope, seen)
}

// checkPresence enforces required keys and the single choice of an action or condition.
func checkPresence(node ast.Node, scope string, seen map[string]bool) error {
	choices, selected := 0, 0
	for _, w := range scopeWords(scope) {
		if in(w.Required, scope) && !seen[w.Key] {
			return nodeError(node, "%s is required", w.Key)
		}
		if in(w.Choice, scope) {
			choices++
			if seen[w.Key] {
				selected++
			}
		}
	}
	if choices > 0 && selected != 1 {
		return nodeError(node, "%s requires exactly one action or condition", scope)
	}
	return nil
}
func checkValue(w Word, node ast.Node, value reflect.Value) error {
	if value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	k := kinds[w.Kind]
	if k.check == nil {
		return nil
	}
	if err := k.check(value); err != nil {
		return nodeError(node, "%s: %v", w.Key, err)
	}
	return nil
}
func decodeMap(node ast.Node, dst reflect.Value) error {
	mapping, ok := node.(ast.MapNode)
	if !ok {
		return nodeError(node, "expected string mapping")
	}
	dst.Set(reflect.MakeMap(dst.Type()))
	it := mapping.MapRange()
	for it.Next() {
		key, ok := it.Key().(*ast.StringNode)
		if !ok {
			return nodeError(it.Key(), "expected string key")
		}
		k := reflect.ValueOf(key.Value)
		if dst.MapIndex(k).IsValid() {
			return nodeError(it.Key(), "duplicate key %q", key.Value)
		}
		value := reflect.New(dst.Type().Elem()).Elem()
		if err := decodeNode(it.Value(), value); err != nil {
			return err
		}
		dst.SetMapIndex(k, value)
	}
	return nil
}
func decodeScalar(node ast.Node, dst reflect.Value) error {
	good := false
	switch dst.Kind() {
	case reflect.String:
		good = node.Type() == ast.StringType || node.Type() == ast.LiteralType
	case reflect.Bool:
		good = node.Type() == ast.BoolType
	case reflect.Int:
		good = node.Type() == ast.IntegerType
	case reflect.Float64:
		good = node.Type() == ast.FloatType || node.Type() == ast.IntegerType
	}
	if !good {
		return nodeError(node, "expected %s", dst.Kind())
	}
	return yaml.NodeToValue(node, dst.Addr().Interface())
}

// Format prints the canonical mapping form using vocabulary order.
func Format(spec *Spec) ([]byte, error) { return yaml.Marshal(canonical(reflect.ValueOf(*spec))) }
func canonical(value reflect.Value) any {
	if value.Kind() == reflect.Pointer {
		return canonical(value.Elem())
	}
	if value.Type() == durationType {
		return quoted(value.Interface().(Duration).String())
	}
	switch value.Kind() {
	case reflect.Struct:
		result := yaml.MapSlice{}
		for _, w := range scopeWords(value.Type().Name()) {
			field := value.FieldByName(w.Bindings[value.Type().Name()])
			if !field.IsZero() || in(w.Required, value.Type().Name()) {
				result = append(result, yaml.MapItem{Key: w.Key, Value: canonical(field)})
			}
		}
		return result
	case reflect.Map:
		return quotedMap(value.Interface().(map[string]string))
	case reflect.String:
		return quoted(value.String())
	case reflect.Slice:
		result := make([]any, value.Len())
		for i := range result {
			result[i] = canonical(value.Index(i))
		}
		return result
	default:
		return value.Interface()
	}
}

// VocabularyReference renders the generated key listing and meanings.
func VocabularyReference() []byte {
	var b strings.Builder
	for _, w := range vocabulary {
		scopes := make([]string, 0, len(w.Bindings))
		for s := range w.Bindings {
			scopes = append(scopes, s)
		}
		sort.Strings(scopes)
		fmt.Fprintf(&b, "%s | %s | %s | required: %s | choice: %s | %s\n", w.Key, strings.Join(scopes, ", "), w.Kind, strings.Join(w.Required, ", "), strings.Join(w.Choice, ", "), w.Meaning)
	}
	return []byte(b.String())
}

// JSONSchema derives strict object keys and value shapes from the vocabulary and kind table.
func JSONSchema() ([]byte, error) {
	defs := map[string]any{}
	for _, w := range vocabulary {
		for scope := range w.Bindings {
			if _, ok := defs[scope]; !ok {
				defs[scope] = schemaObject(scope)
			}
		}
	}
	schema := map[string]any{"$schema": "https://json-schema.org/draft/2020-12/schema", "$ref": "#/$defs/Spec", "$defs": defs}
	data, err := json.MarshalIndent(schema, "", "  ")
	return append(data, '\n'), err
}
func schemaObject(scope string) map[string]any {
	props := map[string]any{}
	req := []string{}
	var choices []string
	for _, w := range scopeWords(scope) {
		shape := kinds[w.Kind].schema()
		shape["description"] = w.Meaning
		if value, ok := defaults[scope][w.Key]; ok {
			if d, isDuration := value.(time.Duration); isDuration {
				value = d.String()
			}
			shape["default"] = value
		}
		props[w.Key] = shape
		if in(w.Required, scope) {
			req = append(req, w.Key)
		}
		if in(w.Choice, scope) {
			choices = append(choices, w.Key)
		}
	}
	object := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(req) > 0 {
		object["required"] = req
	}
	if len(choices) > 0 {
		alternatives := []any{}
		for _, key := range choices {
			alternatives = append(alternatives, map[string]any{"required": []string{key}})
		}
		object["oneOf"] = alternatives
	}
	if w := shorthand(scope); w != nil {
		return map[string]any{"oneOf": []any{object, kinds[w.Kind].schema()}}
	}
	return object
}

type quoted string

// MarshalYAML preserves control characters and whitespace as a quoted scalar.
func (s quoted) MarshalYAML() ([]byte, error) { return json.Marshal(string(s)) }

type quotedMap map[string]string

// MarshalYAML quotes arbitrary file contents, environment values and mapping keys.
func (m quotedMap) MarshalYAML() ([]byte, error) { return json.Marshal(map[string]string(m)) }

// kind is one value contract: the Go type of every bound field, its JSON
// Schema, the check decoding applies, and YAML samples on both sides of its edges.
type kind struct {
	goType  reflect.Type
	schema  func() map[string]any
	check   func(reflect.Value) error
	samples []string
}

// Kind describes one value contract for repository checks.
type Kind struct {
	// Name is the spelling used by Word.Kind.
	Name string
	// Type is the Go type of every bound field, pointers removed.
	Type reflect.Type
	// Samples are YAML values on both sides of the contract's edges.
	Samples []string
	// JSON is the JSON value class the schema accepts: string, integer, number, boolean, array or object.
	JSON string
}

// Kinds returns the value contracts in name order.
func Kinds() []Kind {
	out := make([]Kind, 0, len(kinds))
	for name, k := range kinds {
		out = append(out, Kind{Name: name, Type: k.goType, Samples: append([]string(nil), k.samples...), JSON: jsonClass(k.schema())})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// jsonClass names the JSON value a kind's schema accepts.
func jsonClass(schema map[string]any) string {
	switch {
	case schema["type"] != nil:
		return schema["type"].(string)
	case schema["$ref"] != nil:
		return "object"
	case schema["enum"] != nil:
		return "string"
	}
	switch schema["const"].(type) {
	case bool:
		return "boolean"
	default:
		return "string"
	}
}

func shape(fields map[string]any) func() map[string]any {
	return func() map[string]any {
		out := make(map[string]any, len(fields))
		for k, v := range fields {
			out[k] = v
		}
		return out
	}
}
func ref(name string, t reflect.Type, samples ...string) kind {
	return kind{goType: t, schema: shape(map[string]any{"$ref": "#/$defs/" + name}), samples: samples}
}
func list(elem string, t reflect.Type, samples ...string) kind {
	return kind{goType: t, schema: shape(map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"$ref": "#/$defs/" + elem}}), check: nonempty, samples: samples}
}
func integers(n int, items ...map[string]any) map[string]any {
	return map[string]any{"type": "array", "minItems": n, "maxItems": n, "items": map[string]any{"type": "integer"}, "prefixItems": items}
}
func atLeast(n int) map[string]any { return map[string]any{"type": "integer", "minimum": n} }

// enum accepts exactly the given names, decoded into their named string type.
func enum[name ~string](values []name, samples ...string) kind {
	names := make([]string, len(values))
	for i, value := range values {
		names[i] = string(value)
	}
	return kind{goType: reflect.TypeFor[name](), schema: shape(map[string]any{"enum": names}), check: func(v reflect.Value) error {
		if !in(names, v.String()) {
			return fmt.Errorf("expected %s", strings.Join(names, ", "))
		}
		return nil
	}, samples: samples}
}
func nonempty(v reflect.Value) error {
	if v.Len() == 0 {
		return fmt.Errorf("must not be empty")
	}
	return nil
}

// coordinates requires n integers whose first positions values are client coordinates.
func coordinates(n, positions int) func(reflect.Value) error {
	return func(v reflect.Value) error {
		if v.Len() != n {
			return fmt.Errorf("expected %d integers", n)
		}
		for i := range positions {
			if v.Index(i).Int() < 0 {
				return fmt.Errorf("coordinates must not be negative")
			}
		}
		return nil
	}
}

var (
	stringType  = reflect.TypeFor[string]()
	intsType    = reflect.TypeFor[[]int]()
	stringsType = reflect.TypeFor[map[string]string]()
	boolType    = reflect.TypeFor[bool]()
)

var kinds = map[string]kind{
	"version": {stringType, shape(map[string]any{"const": "1"}), func(v reflect.Value) error {
		if v.String() != "1" {
			return fmt.Errorf("must be '1'")
		}
		return nil
	}, []string{`'1'`, `'2'`, `1`, `''`}},
	"string":     {stringType, shape(map[string]any{"type": "string"}), nil, []string{`x`, `''`, `1`, `[x]`}},
	"identifier": {stringType, shape(map[string]any{"type": "string", "pattern": safeName.String()}), checkIdentifier, []string{`a`, `A-b_c.9`, `'a b'`, `.a`, `''`, `'../x'`, `1`}},
	"regexp": {stringType, shape(map[string]any{"type": "string", "format": "regex"}), func(v reflect.Value) error {
		_, err := regexp.Compile(v.String())
		return err
	}, []string{`'.*'`, `'['`, `''`}},
	"metric_name": {stringType, shape(map[string]any{"type": "string", "pattern": metricPattern.String()}), func(v reflect.Value) error {
		if !metricPattern.MatchString(v.String()) {
			return fmt.Errorf("expected lowercase metric name")
		}
		return nil
	}, []string{`a.b-c_1`, `A`, `''`, `.a`}},
	"window": enum(driver.Windows, `subject`, `active`, `focused`, `''`),
	"button": enum(driver.Buttons, `left`, `right`, `middle`, `wheel-up`, `''`),
	"chord": {stringType, shape(map[string]any{"type": "string"}), func(v reflect.Value) error {
		_, err := driver.ParseChord(v.String())
		return err
	}, []string{`ctrl-a`, `'-'`, `enter`, `A`, `ctrl+a`, `ctrl-`, `Escape`, `''`}},
	"string[]":   {reflect.TypeFor[[]string](), shape(map[string]any{"type": "array", "items": map[string]any{"type": "string"}}), nil, []string{`[a, b]`, `[]`, `[1]`, `x`}},
	"strings":    {stringsType, shape(map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}), nil, []string{`{A: b}`, `{}`, `{A: 1}`, `[a]`}},
	"work_files": {stringsType, shape(map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}), checkWorkFiles, []string{`{a.txt: x}`, `{'{{work}}/a': x}`, `{../a: x}`, `{/abs: x}`}},
	"size":       {intsType, shape(integers(2, map[string]any{"minimum": 1, "maximum": driver.MaxSide}, map[string]any{"minimum": 1, "maximum": driver.MaxSide})), checkSize, []string{`[1, 1]`, `[8192, 3906]`, `[0, 1]`, `[8193, 1]`, `[8192, 8192]`, `[1]`}},
	"point":      {intsType, shape(integers(2, atLeast(0), atLeast(0))), coordinates(2, 2), []string{`[0, 0]`, `[-1, 0]`, `[1]`, `[1, 2, 3]`}},
	"drag":       {intsType, shape(integers(4, atLeast(0), atLeast(0), atLeast(0), atLeast(0))), coordinates(4, 4), []string{`[0, 0, 1, 1]`, `[0, 0, -1, 1]`, `[0, 0, 1]`}},
	"wheel":      {intsType, shape(integers(3, atLeast(0), atLeast(0), map[string]any{"minimum": -maxNotches, "maximum": maxNotches})), checkWheel, []string{`[0, 0, 1]`, `[0, 0, -1000]`, `[0, 0, 1001]`, `[-1, 0, 1]`, `[0, 0]`}},
	"rectangles": {reflect.TypeFor[[][]int](), shape(map[string]any{"type": "array", "items": integers(4, atLeast(0), atLeast(0), atLeast(1), atLeast(1))}), func(v reflect.Value) error {
		return validateMasks(v.Interface().([][]int))
	}, []string{`[[0, 0, 1, 1]]`, `[]`, `[[0, 0, 0, 1]]`, `[[-1, 0, 1, 1]]`, `[[0, 0, 1]]`}},
	"duration": {durationType, shape(map[string]any{"type": "string", "pattern": durationPattern, "not": map[string]any{"pattern": zeroDurationPattern}}), nil, []string{`1ns`, `1s`, `1h`, `0s`, `-1s`, `1`, `x`, `''`}},
	"boolean":  {boolType, shape(map[string]any{"type": "boolean"}), nil, []string{`true`, `false`, `'true'`, `1`}},
	"true": {boolType, shape(map[string]any{"const": true}), func(v reflect.Value) error {
		if !v.Bool() {
			return fmt.Errorf("must be true")
		}
		return nil
	}, []string{`true`, `false`}},
	"channel": {reflect.TypeFor[int](), shape(map[string]any{"type": "integer", "minimum": 0, "maximum": 255}), func(v reflect.Value) error {
		return checkChannel(int(v.Int()))
	}, []string{`0`, `255`, `-1`, `256`, `1.5`}},
	"percentage": {reflect.TypeFor[float64](), shape(map[string]any{"type": "number", "minimum": 0, "maximum": 100}), func(v reflect.Value) error {
		return checkPercent(v.Float())
	}, []string{`0`, `100`, `-0.1`, `100.1`, `.nan`, `5`}},
	"ratio": {reflect.TypeFor[float64](), shape(map[string]any{"type": "number", "exclusiveMinimum": 0}), func(v reflect.Value) error {
		if !(v.Float() > 0) || math.IsInf(v.Float(), 0) {
			return fmt.Errorf("must be a finite positive ratio")
		}
		return nil
	}, []string{`1.5`, `0`, `-1`, `.inf`, `.nan`}},
	"clicks": {reflect.TypeFor[int](), shape(map[string]any{"type": "integer", "minimum": 1, "maximum": 2}), func(v reflect.Value) error {
		if v.Int() < 1 || v.Int() > 2 {
			return fmt.Errorf("must be 1 or 2")
		}
		return nil
	}, []string{`0`, `1`, `2`, `3`}},
	"iterations": {reflect.TypeFor[int](), shape(map[string]any{"type": "integer", "minimum": 1, "maximum": maxRepeat}), func(v reflect.Value) error {
		if v.Int() < 1 || v.Int() > maxRepeat {
			return fmt.Errorf("must be in 1..%d", maxRepeat)
		}
		return nil
	}, []string{`0`, `1`, `1000`, `1001`}},
	"Suite":      ref("Suite", reflect.TypeFor[Suite]()),
	"App":        ref("App", reflect.TypeFor[App](), `{command: app, size: [320, 240]}`, `{command: app}`, `{size: [1, 1]}`, `{}`, `x`),
	"Signal":     ref("Signal", reflect.TypeFor[Signal]()),
	"Stability":  ref("Stability", reflect.TypeFor[Stability](), `{}`, `{timeout: 1s}`, `{stable_for: 2s, timeout: 1s}`, `x`),
	"Threshold":  ref("Threshold", reflect.TypeFor[Threshold](), `{channel: 1}`, `{}`, `{percent: 101}`, `x`),
	"Repeat":     ref("Repeat", reflect.TypeFor[Repeat]()),
	"Assert":     ref("Assert", reflect.TypeFor[Assert]()),
	"RSSGrowth":  ref("RSSGrowth", reflect.TypeFor[RSSGrowth]()),
	"Wait":       ref("Wait", reflect.TypeFor[Wait]()),
	"Shot":       ref("Shot", reflect.TypeFor[Shot]()),
	"Scenario[]": list("Scenario", reflect.TypeFor[[]Scenario](), `[]`),
	"Step[]":     list("Step", reflect.TypeFor[[]Step](), `[{key: x}]`, `[]`, `x`),
}
