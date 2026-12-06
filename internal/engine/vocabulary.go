package engine

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
)

// Word declares one spelling, type and meaning across all of its allowed scopes.
type Word struct {
	// Key is the only accepted YAML spelling.
	Key string
	// Bindings maps object names to implementation fields.
	Bindings map[string]string
	// Kind describes the value contract.
	Kind string
	// Meaning describes the same behavior in every scope.
	Meaning string
	// Required lists scopes in which the key must occur.
	Required []string
	// Choice marks an action or wait condition that excludes the others in its scope.
	Choice bool
}

var vocabulary = []Word{
	{"version", map[string]string{"Spec": "Version"}, "version", "Schema version, currently 1.", []string{"Spec"}, false},
	{"suite", map[string]string{"Spec": "Suite"}, "Suite", "Suite report label.", nil, false},
	{"app", map[string]string{"Spec": "App", "Scenario": "App"}, "App", "Application launch configuration.", nil, false},
	{"settling", map[string]string{"Spec": "Stable", "Scenario": "Stable"}, "Stability", "Automatic visual settling after launch and input.", nil, false},
	{"threshold", map[string]string{"Spec": "Compare", "Shot": "Threshold"}, "Threshold", "Allowed channel delta and changed-pixel percentage.", nil, false},
	{"scenarios", map[string]string{"Spec": "Scenarios"}, "Scenario[]", "Isolated scenarios to execute.", []string{"Spec"}, false},
	{"name", map[string]string{"Suite": "Name", "Scenario": "Name", "Shot": "Name"}, "string", "Identifier used to label the object.", []string{"Scenario", "Shot", "Suite"}, false},
	{"command", map[string]string{"App": "Command"}, "string", "Executable to launch without a shell.", []string{"App"}, false},
	{"args", map[string]string{"App": "Args"}, "string[]", "Literal application arguments.", nil, false},
	{"env", map[string]string{"App": "Env"}, "strings", "Application environment overrides.", nil, false},
	{"cwd", map[string]string{"App": "Cwd"}, "string", "Application working directory, relative to the spec.", nil, false},
	{"window_title", map[string]string{"App": "WindowTitle"}, "string", "Go regular expression filtering eligible initial or replacement subject titles. Omission accepts any title; focus changes never replace a live subject.", nil, false},
	{"size", map[string]string{"App": "Size"}, "point", "Logical client width and height.", []string{"App"}, false},
	{"signal", map[string]string{"App": "Ready"}, "Signal", "Application readiness file contract.", nil, false},
	{"copy_files", map[string]string{"App": "CopyFiles"}, "strings", "Work destinations mapped to source filenames.", nil, false},
	{"files", map[string]string{"App": "Files"}, "strings", "Work destinations mapped to text contents.", nil, false},
	{"file", map[string]string{"Signal": "File"}, "string", "Signal filename, relative to the application working directory.", []string{"Signal"}, false},
	{"value", map[string]string{"Signal": "Value"}, "string", "Expected signal content after trimming whitespace.", []string{"Signal"}, false},
	{"duration", map[string]string{"Signal": "Duration"}, "duration", "Minimum continuous signal hold interval.", nil, false},
	{"timeout", map[string]string{"App": "Timeout", "Signal": "Timeout", "Stability": "Timeout", "Wait": "Timeout"}, "duration", "Maximum time allowed for the condition or each driver operation (app default: 30s); does not limit the application lifetime.", nil, false},
	{"quiet", map[string]string{"Stability": "Quiet"}, "duration", "Minimum interval without visible changes.", nil, false},
	{"after_input", map[string]string{"Stability": "AfterInput", "Step": "AfterInput"}, "boolean", "Whether input is followed by automatic settling.", nil, false},
	{"masks", map[string]string{"Stability": "Masks", "Wait": "Masks", "Shot": "Masks"}, "rectangles", "Client rectangles excluded from visual changes.", nil, false},
	{"channel", map[string]string{"Threshold": "Channel"}, "channel", "Largest permitted RGB channel delta, 0 through 255.", nil, false},
	{"percent", map[string]string{"Threshold": "Percent"}, "percentage", "Largest permitted changed-pixel percentage, 0 through 100.", nil, false},
	{"steps", map[string]string{"Scenario": "Steps", "Repeat": "Steps"}, "Step[]", "Ordered scenario actions.", []string{"Scenario", "Repeat"}, false},
	{"window", map[string]string{"Step": "Window"}, "window", "Step-local subject or active client for input, waits and capture; omission selects the launch subject, replaced only after destruction. Active waits up to app.timeout for the window manager to report an active application client other than the subject; it is not resized, and its shots have its own size, flattened onto opaque black like every capture. A destroyed explicit target returns to the subject.", nil, false},
	{"measure", map[string]string{"Step": "Measure"}, "metric_name", "Scenario-local metric label without the scenario prefix; completion uses the following condition wait or automatic settling.", nil, false},
	{"repeat", map[string]string{"Step": "Repeat"}, "Repeat", "Repeated action sequence.", nil, true},
	{"expect", map[string]string{"Scenario": "Expect"}, "Expect", "Machine-independent assertions.", nil, false},
	{"rss_growth", map[string]string{"Expect": "RSSGrowth"}, "RSSGrowth", "Relative resident memory growth between repeated samples.", []string{"Expect"}, false},
	{"after", map[string]string{"RSSGrowth": "After"}, "metric_name", "Repeated measurement whose first and last RSS samples are compared.", []string{"RSSGrowth"}, false},
	{"at_most", map[string]string{"RSSGrowth": "AtMost"}, "number", "Maximum last-to-first resident memory ratio.", []string{"RSSGrowth"}, false},
	{"key", map[string]string{"Step": "Key"}, "string", "Named key or chord to send.", nil, true},
	{"type", map[string]string{"Step": "Type"}, "string", "Literal text to type.", nil, true},
	{"click", map[string]string{"Step": "Click"}, "point", "Client position to click.", nil, true},
	{"button", map[string]string{"Step": "Button"}, "button", "Click button: left, right or middle.", nil, false},
	{"count", map[string]string{"Step": "Count", "Repeat": "Count"}, "count", "Number of executions.", []string{"Repeat"}, false},
	{"move", map[string]string{"Step": "Move"}, "point", "Client position to move the pointer to.", nil, true},
	{"drag", map[string]string{"Step": "Drag"}, "drag", "Client start and end coordinates [x1,y1,x2,y2].", nil, true},
	{"wheel", map[string]string{"Step": "Wheel"}, "wheel", "Client coordinates and signed wheel notches [x,y,notches].", nil, true},
	{"modifiers", map[string]string{"Step": "Modifiers"}, "string[]", "Keys held during the input action.", nil, false},
	{"wait", map[string]string{"Step": "Wait"}, "Wait", "One waiting condition.", nil, true},
	{"allow_blank", map[string]string{"Shot": "AllowBlank"}, "boolean", "Explicitly permit a uniform or entirely transparent checkpoint; defaults to false and ignores masks when checking for blank frames.", nil, false},
	{"shot", map[string]string{"Step": "Shot"}, "Shot", "Approved image comparison or update.", nil, true},
	{"for", map[string]string{"Wait": "For"}, "duration", "Explicit wait duration.", nil, true},
	{"stable", map[string]string{"Wait": "Stable"}, "duration", "Required visual quiet interval.", nil, true},
	{"ready", map[string]string{"Wait": "Ready"}, "true", "Wait for the configured application signal.", nil, true},
	{"screen", map[string]string{"Wait": "Screen"}, "string", "Approved image name to wait for.", nil, true},
}

// Vocabulary returns an independent copy of the authoritative key definitions.
func Vocabulary() []Word {
	out := make([]Word, len(vocabulary))
	for i, w := range vocabulary {
		out[i] = w
		out[i].Required = append([]string(nil), w.Required...)
		out[i].Bindings = map[string]string{}
		for scope, field := range w.Bindings {
			out[i].Bindings[scope] = field
		}
	}
	return out
}
func required(w Word, scope string) bool {
	for _, s := range w.Required {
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
		if required(w, scope) {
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
			return decodeNode(node, dst.FieldByName(word.Bindings[scope]))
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
		if err := checkWord(word, field); err != nil {
			return nodeError(it.Value(), "%s: %v", word.Key, err)
		}
	}
	choices, selected := 0, 0
	for _, w := range scopeWords(scope) {
		if required(w, scope) && !seen[w.Key] {
			return nodeError(node, "%s is required", w.Key)
		}
		if w.Choice {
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
func checkWord(w Word, value reflect.Value) error {
	if value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	switch w.Kind {
	case "metric_name":
		if !metricName.MatchString(value.String()) {
			return fmt.Errorf("expected lowercase metric name")
		}
	case "count":
		if value.Int() < 1 {
			return fmt.Errorf("count must be positive")
		}
	case "version":
		if value.String() != "1" {
			return fmt.Errorf("must be '1'")
		}
	case "channel":
		if value.Int() < 0 || value.Int() > 255 {
			return fmt.Errorf("must be in 0..255")
		}
	case "percentage":
		if !(value.Float() >= 0 && value.Float() <= 100) {
			return fmt.Errorf("must be in 0..100")
		}

	case "duration":
		if value.String() == "" {
			return fmt.Errorf("duration must not be empty")
		}
		_, err := duration(value.String(), 0)
		return err
	case "true":
		if !value.Bool() {
			return fmt.Errorf("must be true")
		}
	case "point", "drag", "wheel":
		n := map[string]int{"point": 2, "drag": 4, "wheel": 3}[w.Kind]
		if value.Len() != n {
			return fmt.Errorf("expected %d integers", n)
		}
	case "rectangles":
		return validateMasks(value.Interface().([][]int))
	case "window":
		if value.String() != "subject" && value.String() != "active" {
			return fmt.Errorf("expected subject or active")
		}
	case "button":
		if value.String() != "left" && value.String() != "right" && value.String() != "middle" {
			return fmt.Errorf("expected left, right or middle")
		}
	}
	return nil
}

// Format prints the canonical mapping form using vocabulary order.
func Format(spec *Spec) ([]byte, error) { return yaml.Marshal(canonical(reflect.ValueOf(*spec))) }
func canonical(value reflect.Value) any {
	if value.Kind() == reflect.Pointer {
		return canonical(value.Elem())
	}
	switch value.Kind() {
	case reflect.Struct:
		result := yaml.MapSlice{}
		for _, w := range scopeWords(value.Type().Name()) {
			field := value.FieldByName(w.Bindings[value.Type().Name()])
			if !field.IsZero() || required(w, value.Type().Name()) {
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
		fmt.Fprintf(&b, "%s | %s | %s | required: %s | choice: %t | %s\n", w.Key, strings.Join(scopes, ", "), w.Kind, strings.Join(w.Required, ", "), w.Choice, w.Meaning)
	}
	return []byte(b.String())
}

// JSONSchema derives strict object keys and value shapes from the vocabulary.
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
	for _, w := range scopeWords(scope) {
		shape := schemaKind(w.Kind)
		shape["description"] = w.Meaning
		props[w.Key] = shape
		if required(w, scope) {
			req = append(req, w.Key)
		}
	}
	object := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(req) > 0 {
		object["required"] = req
	}
	var choices []string
	for _, w := range scopeWords(scope) {
		if w.Choice {
			choices = append(choices, w.Key)
		}
	}
	if len(choices) > 0 {
		alternatives := []any{}
		for _, key := range choices {
			alternatives = append(alternatives, map[string]any{"required": []string{key}})
		}
		object["oneOf"] = alternatives
	}
	if w := shorthand(scope); w != nil {
		return map[string]any{"oneOf": []any{object, schemaKind(w.Kind)}}
	}
	return object
}
func schemaKind(kind string) map[string]any {
	if strings.HasSuffix(kind, "[]") {
		return map[string]any{"type": "array", "items": schemaKind(strings.TrimSuffix(kind, "[]"))}
	}
	switch kind {
	case "metric_name":
		return map[string]any{"type": "string", "pattern": metricName.String()}
	case "count":
		return map[string]any{"type": "integer", "minimum": 1}
	case "version":
		return map[string]any{"const": "1"}
	case "channel":
		return map[string]any{"type": "integer", "minimum": 0, "maximum": 255}
	case "percentage":
		return map[string]any{"type": "number", "minimum": 0, "maximum": 100}

	case "string", "boolean", "integer", "number":
		return map[string]any{"type": kind}
	case "strings":
		return map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}
	case "duration":
		return map[string]any{"type": "string", "pattern": `^\+?(([0-9]+(\.[0-9]*)?|\.[0-9]+)(ns|us|µs|μs|ms|s|m|h))+$`}
	case "true":
		return map[string]any{"const": true}
	case "window":
		return map[string]any{"enum": []string{"subject", "active"}}
	case "button":
		return map[string]any{"enum": []string{"left", "right", "middle"}}
	case "point", "drag", "wheel", "rectangle":
		n := map[string]int{"point": 2, "drag": 4, "wheel": 3, "rectangle": 4}[kind]
		return map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "minItems": n, "maxItems": n}
	case "rectangles":
		return map[string]any{"type": "array", "items": schemaKind("rectangle")}
	default:
		return map[string]any{"$ref": "#/$defs/" + kind}
	}
}

type quoted string

// MarshalYAML preserves control characters and whitespace as a quoted scalar.
func (s quoted) MarshalYAML() ([]byte, error) { return json.Marshal(string(s)) }

type quotedMap map[string]string

// MarshalYAML quotes arbitrary file contents, environment values and mapping keys.
func (m quotedMap) MarshalYAML() ([]byte, error) { return json.Marshal(map[string]string(m)) }

func validateChoice(value reflect.Value) error {
	count := 0
	for _, w := range scopeWords(value.Type().Name()) {
		if w.Choice && !value.FieldByName(w.Bindings[value.Type().Name()]).IsZero() {
			count++
		}
	}
	if count != 1 {
		return fmt.Errorf("%s requires exactly one action or condition", value.Type().Name())
	}
	return nil
}
