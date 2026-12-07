package engine

import (
	"encoding/json"
	"fmt"
	"maps"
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
	// Qualifies maps a scope to the choice key this key may accompany there;
	// beside it the key qualifies that condition instead of selecting its own.
	Qualifies map[string]string
	// Expands reports that ${name} references in the value expand when the
	// scenario runs; parsing rejects a name no scenario can define.
	Expands bool
}

var step, wait = []string{"Step"}, []string{"Wait"}

var vocabulary = []Word{
	{"version", map[string]string{"Spec": "Version"}, "version", "Schema version, currently 1.", []string{"Spec"}, nil, nil, false},
	{"suite", map[string]string{"Spec": "Suite"}, "Suite", "Suite report label.", nil, nil, nil, false},
	{"app", map[string]string{"Spec": "App", "Scenario": "App"}, "App", "Application launch configuration. A scenario's app overrides the suite's key by key; a written list, map or object replaces the suite's whole value. command and size are required once merged.", nil, nil, nil, false},
	{"settling", map[string]string{"Spec": "Settling", "Scenario": "Settling"}, "Settling", "Automatic visual settling after launch and input. A scenario's settling overrides the suite's key by key.", nil, nil, nil, false},
	{"threshold", map[string]string{"Spec": "Threshold", "Shot": "Threshold"}, "Threshold", "Allowed channel delta and changed-pixel percentage.", nil, nil, nil, false},
	{"scenarios", map[string]string{"Spec": "Scenarios"}, "Scenario[]", "Isolated scenarios to execute.", []string{"Spec"}, nil, nil, false},
	{"name", map[string]string{"Suite": "Name", "Scenario": "Name", "Shot": "Name"}, "identifier", "Filesystem-safe identifier that labels the object.", []string{"Scenario", "Shot", "Suite"}, nil, nil, false},
	{"command", map[string]string{"App": "Command"}, "string", "Program to launch: split into words with shell quoting and executed directly, unless shell is true.", nil, nil, nil, true},
	{"shell", map[string]string{"App": "Shell"}, "boolean", "Runs command through /bin/sh -c, for pipes, redirects and shell expansion.", nil, nil, nil, false},
	{"env", map[string]string{"App": "Env"}, "strings", "Application environment overrides.", nil, nil, nil, true},
	{"cwd", map[string]string{"App": "Cwd"}, "dir", "Application working directory: an absolute directory, or a directory inside the scenario workdir.", nil, nil, nil, true},
	{"window_title", map[string]string{"App": "WindowTitle"}, "regexp", "Go regular expression filtering eligible initial or replacement subject titles. Omission accepts any title; focus changes never replace a live subject.", nil, nil, nil, false},
	{"size", map[string]string{"App": "Size"}, "size", "Logical client width and height.", nil, nil, nil, false},
	{"ready", map[string]string{"App": "Ready"}, "Ready", "Readiness probe on a file: the steps start once the file exists and is non-empty, or equals the given text; every input waits for it to hold, at once when it has held for stable_for since its last write, and every shot waits for it to hold again.", nil, nil, nil, false},
	{"quit", map[string]string{"App": "Quit"}, "Quit", "Clean exit protocol: when the scenario ends kago creates the file and waits up to timeout for the application to exit. Without it kago sends WM_DELETE_WINDOW and waits one second, then SIGTERM, then SIGKILL after one second.", nil, nil, nil, false},
	{"fixtures", map[string]string{"App": "Fixtures"}, "Fixture[]", "Files written into the scenario workdir before launch, each from inline content or copied from a file beside the spec.", nil, nil, nil, false},
	{"path", map[string]string{"Fixture": "Path"}, "workdir_file", "The file to create in the scenario workdir.", []string{"Fixture"}, nil, nil, true},
	{"content", map[string]string{"Fixture": "Content"}, "string", "Inline text content of the file.", nil, nil, nil, true},
	{"from", map[string]string{"Fixture": "From"}, "spec_file", "Copies an existing file, resolved relative to the spec file's directory unless absolute.", nil, nil, nil, true},
	{"file", map[string]string{"Ready": "File", "Quit": "File", "Wait": "File"}, "workdir_file", "File in the scenario workdir. app.ready and a file wait read it and hold once it exists and is non-empty, or equals the given text; app.quit creates it to ask the application to quit.", []string{"Ready", "Quit"}, wait, nil, true},
	{"equals", map[string]string{"Ready": "Equals", "Wait": "Equals"}, "string", "Text the file must equal, with CRLF read as LF and one trailing newline ignored on both sides.", nil, nil, nil, true},
	{"timeout", map[string]string{"App": "Timeout", "Ready": "Timeout", "Quit": "Timeout", "Settling": "Timeout", "Wait": "Timeout"}, "duration", "Maximum time allowed for the condition, the application's exit, or each driver operation; does not limit the application lifetime. A wait defaults to 10s for stable_for and screen and to 5s for file; delay takes none.", nil, nil, nil, false},
	{"stable_for", map[string]string{"Ready": "StableFor", "Settling": "StableFor", "Step": "StableFor", "Wait": "StableFor"}, "duration", "How long the observed state must hold without interruption: the file of app.ready or a file wait, or else the unmasked pixels. In a wait, stable_for alone is the visual condition; beside file it is how long the file must hold. On an input step it replaces settling.stable_for in the settling after that input.", nil, wait, map[string]string{"Wait": "file"}, false},
	{"after_input", map[string]string{"Settling": "AfterInput", "Step": "AfterInput"}, "boolean", "Whether input is followed by automatic settling.", nil, nil, nil, false},
	{"masks", map[string]string{"Settling": "Masks", "Wait": "Masks", "Shot": "Masks"}, "rectangles", "Client rectangles excluded from visual changes.", nil, nil, nil, false},
	{"channel", map[string]string{"Threshold": "Channel"}, "channel", "Largest permitted RGB channel delta, 0 through 255.", nil, nil, nil, false},
	{"percent", map[string]string{"Threshold": "Percent"}, "percentage", "Largest permitted changed-pixel percentage, 0 through 100.", nil, nil, nil, false},
	{"steps", map[string]string{"Scenario": "Steps", "Repeat": "Steps"}, "Step[]", "Ordered scenario actions.", []string{"Scenario", "Repeat"}, nil, nil, false},
	{"window", map[string]string{"Step": "Window"}, "window", "Step-local subject or active client for input, waits and capture; omission selects the launch subject, replaced only after destruction. Active waits up to app.timeout for the window manager to report an active application client other than the subject; it is not resized, and its shots have its own size, flattened onto opaque black like every capture. A destroyed explicit target returns to the subject.", nil, nil, nil, false},
	{"measure", map[string]string{"Step": "Measure", "RSSGrowth": "Measure"}, "metric_name", "Scenario-local metric label without the scenario prefix: an input step records its latency and resident memory under it, and rss_growth compares the first and last memory samples recorded under it. Completion is the following condition wait, or automatic settling, observed after the input: the pixels change, the approved image appears only after the input, or the file is written, or read not holding, after the input before it holds for stable_for.", []string{"RSSGrowth"}, nil, nil, false},
	{"repeat", map[string]string{"Step": "Repeat"}, "Repeat", "Repeated action sequence.", nil, step, nil, false},
	{"assert", map[string]string{"Scenario": "Assert"}, "Assert", "Machine-independent assertions checked after the steps.", nil, nil, nil, false},
	{"rss_growth", map[string]string{"Assert": "RSSGrowth"}, "RSSGrowth", "Relative resident memory growth between repeated samples.", []string{"Assert"}, nil, nil, false},
	{"at_most", map[string]string{"RSSGrowth": "AtMost"}, "ratio", "Maximum last-to-first resident memory ratio.", []string{"RSSGrowth"}, nil, nil, false},
	{"key", map[string]string{"Step": "Key"}, "chord", "Named key or chord to send, keys joined with '-' (ctrl-a, ctrl-shift-n, f10).", nil, step, nil, false},
	{"type", map[string]string{"Step": "Type"}, "string", "Literal text to type.", nil, step, nil, true},
	{"click", map[string]string{"Step": "Click"}, "point", "Client position to click.", nil, step, nil, false},
	{"button", map[string]string{"Step": "Button"}, "button", "Click button: left, right or middle.", nil, nil, nil, false},
	{"times", map[string]string{"Step": "Times"}, "clicks", "Presses the click button this many times as one click sequence: 1, or 2 for a double click.", nil, nil, nil, false},
	{"count", map[string]string{"Repeat": "Count"}, "iterations", "Number of times the repeated steps run, 1 through 1000.", []string{"Repeat"}, nil, nil, false},
	{"move", map[string]string{"Step": "Move"}, "point", "Client position to move the pointer to.", nil, step, nil, false},
	{"drag", map[string]string{"Step": "Drag"}, "drag", "Client start and end coordinates [x1,y1,x2,y2].", nil, step, nil, false},
	{"wheel", map[string]string{"Step": "Wheel"}, "wheel", "Client coordinates and signed wheel notches [x,y,notches].", nil, step, nil, false},
	{"mods", map[string]string{"Step": "Mods"}, "modifiers", "Modifier keys held during a click, move, drag or wheel: ctrl, alt, shift or super. A key holds its modifiers in its chord.", nil, nil, nil, false},
	{"wait", map[string]string{"Step": "Wait"}, "Wait", "One waiting condition: delay, stable_for, screen or file.", nil, step, nil, false},
	{"allow_blank", map[string]string{"Shot": "AllowBlank"}, "boolean", "Explicitly permit a uniform checkpoint or an entirely transparent approved image; ignores masks when checking for blank frames.", nil, nil, nil, false},
	{"shot", map[string]string{"Step": "Shot"}, "Shot", "Approved image comparison or update. With app.ready, the capture waits for the ready file to hold, and settles the screen again after a busy period.", nil, step, nil, false},
	{"delay", map[string]string{"Wait": "Delay"}, "duration", "Fixed wait, for when no observable condition exists.", nil, wait, nil, false},
	{"screen", map[string]string{"Wait": "Screen"}, "identifier", "Approved image name to wait for.", nil, wait, nil, false},
}

// expansionNote ends the meaning of every key whose value expands references.
const expansionNote = " ${name} references expand."

// meaning is the published meaning: the authored text, plus the expansion
// note for a key that expands references.
func (w Word) meaning() string {
	if w.Expands {
		return w.Meaning + expansionNote
	}
	return w.Meaning
}

// Vocabulary returns an independent copy of the authoritative key definitions.
func Vocabulary() []Word {
	out := make([]Word, len(vocabulary))
	for i, w := range vocabulary {
		out[i] = w
		out[i].Required = append([]string(nil), w.Required...)
		out[i].Choice = append([]string(nil), w.Choice...)
		out[i].Qualifies = maps.Clone(w.Qualifies)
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

// decoder records the source line of every decoded object by its address.
type decoder map[uintptr]int

func (d decoder) node(node ast.Node, dst reflect.Value) error {
	if dst.Kind() == reflect.Pointer {
		dst.Set(reflect.New(dst.Type().Elem()))
		return d.node(node, dst.Elem())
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
		return d.object(node, dst)
	case reflect.Slice:
		seq, ok := node.(*ast.SequenceNode)
		if !ok {
			return nodeError(node, "expected sequence")
		}
		dst.Set(reflect.MakeSlice(dst.Type(), len(seq.Values), len(seq.Values)))
		for i, v := range seq.Values {
			if err := d.node(v, dst.Index(i)); err != nil {
				return err
			}
		}
		return nil
	case reflect.Map:
		return d.stringMap(node, dst)
	default:
		return decodeScalar(node, dst)
	}
}
func (d decoder) object(node ast.Node, dst reflect.Value) error {
	d[dst.Addr().Pointer()] = node.GetToken().Position.Line
	scope := dst.Type().Name()
	if node.Type() == ast.StringType {
		if word := shorthand(scope); word != nil {
			field := dst.FieldByName(word.Bindings[scope])
			if err := d.node(node, field); err != nil {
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
	values := map[string]ast.Node{}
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
		values[key.Value] = it.Value()
		field := dst.FieldByName(word.Bindings[scope])
		if err := d.node(it.Value(), field); err != nil {
			return err
		}
		if err := checkValue(word, it.Value(), field); err != nil {
			return err
		}
	}
	if err := checkPresence(node, scope, seen); err != nil {
		return err
	}
	return checkExpansions(scope, dst, values)
}

// checkExpansions rejects, in every expanding field of one object, a
// reference to a name no scenario defines. With shell: true a command leaves
// such a reference to the shell.
func checkExpansions(scope string, dst reflect.Value, values map[string]ast.Node) error {
	shell := dst.FieldByName("Shell")
	for key, node := range values {
		w := wordOf(key)
		if !w.Expands || key == "command" && shell.IsValid() && !shell.IsNil() && shell.Elem().Bool() {
			continue
		}
		field := dst.FieldByName(w.Bindings[scope])
		if field.Kind() == reflect.Pointer {
			field = field.Elem()
		}
		texts := []string{field.String()}
		if field.Kind() == reflect.Map {
			texts = texts[:0]
			for _, k := range field.MapKeys() {
				texts = append(texts, field.MapIndex(k).String())
			}
		}
		for _, text := range texts {
			if err := checkReferences(key, text); err != nil {
				return nodeError(node, "%v", err)
			}
		}
	}
	return nil
}

// wordOf returns the word spelled key.
func wordOf(key string) Word {
	for _, w := range vocabulary {
		if w.Key == key {
			return w
		}
	}
	return Word{}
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
			if seen[w.Key] && !seen[w.Qualifies[scope]] {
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
func (d decoder) stringMap(node ast.Node, dst reflect.Value) error {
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
		if err := d.node(it.Value(), value); err != nil {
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
		return scalar(value.Interface().(Duration).String())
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
		return blockMap(value.Interface().(map[string]string))
	case reflect.String:
		return scalar(value.String())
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
		var qualifies []string
		for _, s := range scopes {
			if q := w.Qualifies[s]; q != "" {
				qualifies = append(qualifies, s+"."+q)
			}
		}
		fmt.Fprintf(&b, "%s | %s | %s | required: %s | choice: %s | qualifies: %s | %s\n", w.Key, strings.Join(scopes, ", "), w.Kind, strings.Join(w.Required, ", "), strings.Join(w.Choice, ", "), strings.Join(qualifies, ", "), w.meaning())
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
	var choices []Word
	for _, w := range scopeWords(scope) {
		shape := kinds[w.Kind].schema()
		shape["description"] = w.meaning()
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
			choices = append(choices, w)
		}
	}
	object := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(req) > 0 {
		object["required"] = req
	}
	if len(choices) > 0 {
		alternatives := []any{}
		for _, w := range choices {
			alternative := map[string]any{"required": []string{w.Key}}
			if q := w.Qualifies[scope]; q != "" {
				alternative["not"] = map[string]any{"required": []string{q}}
			}
			alternatives = append(alternatives, alternative)
		}
		object["oneOf"] = alternatives
	}
	if w := shorthand(scope); w != nil {
		return map[string]any{"oneOf": []any{object, kinds[w.Kind].schema()}}
	}
	return object
}

// scalar is a string printed plain or as a block literal where YAML reads it
// back unchanged, and double-quoted otherwise, so control characters and
// surrounding whitespace survive.
type scalar string

// MarshalYAML lets go-yaml print text in context when that spelling reads
// back as the same string, and double-quotes it otherwise.
func (s scalar) MarshalYAML() (any, error) {
	if _, ok := plainScalar(string(s)); ok {
		return string(s), nil
	}
	return quoted(s), nil
}

type quoted string

// MarshalYAML double-quotes the text with JSON escapes.
func (s quoted) MarshalYAML() ([]byte, error) { return json.Marshal(string(s)) }

// plainScalar returns go-yaml's own spelling of text when it reads back
// unchanged and holds no control character other than a newline.
func plainScalar(text string) ([]byte, bool) {
	for _, r := range text {
		if r != '\n' && (r < ' ' || r == 0x7f || r == '\u2028' || r == '\u2029' || r == '\u0085') {
			return nil, false
		}
	}
	data, err := yaml.Marshal(text)
	if err != nil {
		return nil, false
	}
	var back string
	if err := yaml.Unmarshal(data, &back); err != nil || back != text {
		return nil, false
	}
	return data, true
}

// blockMap prints a string map in block style with sorted keys; a key that
// cannot be printed plainly makes the whole map a quoted flow mapping.
func blockMap(m map[string]string) any {
	keys := make([]string, 0, len(m))
	for key := range m {
		if _, ok := plainScalar(key); !ok || strings.Contains(key, "\n") {
			return flowMap(m)
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	items := yaml.MapSlice{}
	for _, key := range keys {
		items = append(items, yaml.MapItem{Key: key, Value: scalar(m[key])})
	}
	return items
}

type flowMap map[string]string

// MarshalYAML quotes every key and value as a JSON object.
func (m flowMap) MarshalYAML() ([]byte, error) { return json.Marshal(map[string]string(m)) }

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
	// Resolve resolves an expanded path of a path kind against its base directory; nil for other kinds.
	Resolve func(base, path string) (string, error)
	// Checked reports whether decoding applies a value check beyond the YAML type.
	Checked bool
}

// Kinds returns the value contracts in name order.
func Kinds() []Kind {
	out := make([]Kind, 0, len(kinds))
	for name, k := range kinds {
		out = append(out, Kind{Name: name, Type: k.goType, Samples: append([]string(nil), k.samples...), JSON: jsonClass(k.schema()), Resolve: resolvers[name], Checked: k.check != nil})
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
	}
	return "string"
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

// modifiers accepts a non-empty list of distinct driver modifiers.
func modifiers(samples ...string) kind {
	names := make([]string, len(driver.Modifiers))
	for i, m := range driver.Modifiers {
		names[i] = string(m)
	}
	schema := shape(map[string]any{"type": "array", "minItems": 1, "uniqueItems": true, "items": map[string]any{"enum": names}})
	return kind{goType: reflect.TypeFor[[]driver.Modifier](), schema: schema, check: func(v reflect.Value) error {
		seen := map[string]bool{}
		for i := range v.Len() {
			name := v.Index(i).String()
			if !in(names, name) || seen[name] {
				return fmt.Errorf("expected distinct modifiers from %s", strings.Join(names, ", "))
			}
			seen[name] = true
		}
		return nonempty(v)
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
	"modifiers":    modifiers(`[ctrl]`, `[ctrl, shift, alt, super]`, `[banana]`, `[Ctrl]`, `[]`, `[ctrl, ctrl]`, `[1]`, `ctrl`),
	"strings":      {stringsType, shape(map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}), nil, []string{`{A: b}`, `{}`, `{A: 1}`, `[a]`}},
	"workdir_file": {stringType, shape(map[string]any{"type": "string"}), checkPath("workdir_file"), []string{`a.txt`, `'${workdir}/a'`, `../a`, `/abs`, `a/../../b`, `'${workdir}/../a'`, `'$${workdir}/a'`}},
	"spec_file":    {stringType, shape(map[string]any{"type": "string"}), nil, []string{`setup.txt`, `/abs`, `../a`}},
	"dir":          {stringType, shape(map[string]any{"type": "string"}), checkPath("dir"), []string{`sub`, `/abs`, `../a`, `'${workdir}'`, `'.'`}},
	"size":         {intsType, shape(integers(2, map[string]any{"minimum": 1, "maximum": driver.MaxSide}, map[string]any{"minimum": 1, "maximum": driver.MaxSide})), checkSize, []string{`[1, 1]`, `[8192, 3906]`, `[0, 1]`, `[8193, 1]`, `[8192, 8192]`, `[1]`}},
	"point":        {intsType, shape(integers(2, atLeast(0), atLeast(0))), coordinates(2, 2), []string{`[0, 0]`, `[-1, 0]`, `[1]`, `[1, 2, 3]`}},
	"drag":         {intsType, shape(integers(4, atLeast(0), atLeast(0), atLeast(0), atLeast(0))), coordinates(4, 4), []string{`[0, 0, 1, 1]`, `[0, 0, -1, 1]`, `[0, 0, 1]`}},
	"wheel":        {intsType, shape(integers(3, atLeast(0), atLeast(0), map[string]any{"minimum": -maxNotches, "maximum": maxNotches})), checkWheel, []string{`[0, 0, 1]`, `[0, 0, -1000]`, `[0, 0, 1001]`, `[-1, 0, 1]`, `[0, 0]`}},
	"rectangles": {reflect.TypeFor[[][]int](), shape(map[string]any{"type": "array", "items": integers(4, atLeast(0), atLeast(0), atLeast(1), atLeast(1))}), func(v reflect.Value) error {
		return validateMasks(v.Interface().([][]int))
	}, []string{`[[0, 0, 1, 1]]`, `[]`, `[[0, 0, 0, 1]]`, `[[-1, 0, 1, 1]]`, `[[0, 0, 1]]`}},
	"duration": {durationType, shape(map[string]any{"type": "string", "pattern": durationPattern, "not": map[string]any{"pattern": zeroDurationPattern}}), nil, []string{`1ns`, `1s`, `1h`, `0s`, `-1s`, `1`, `x`, `''`}},
	"boolean":  {boolType, shape(map[string]any{"type": "boolean"}), nil, []string{`true`, `false`, `'true'`, `1`}},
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
	"App":        ref("App", reflect.TypeFor[App](), `{command: app, size: [320, 240]}`, `{command: app, size: [0, 1]}`, `{command: app, size: [1, 1], bogus: 1}`, `x`),
	"Ready":      ref("Ready", reflect.TypeFor[Ready]()),
	"Quit":       ref("Quit", reflect.TypeFor[Quit]()),
	"Fixture[]":  list("Fixture", reflect.TypeFor[[]Fixture](), `[{path: a}]`, `[]`, `x`),
	"Settling":   ref("Settling", reflect.TypeFor[Settling](), `{}`, `{timeout: 1s}`, `{stable_for: 2s, timeout: 1s}`, `x`),
	"Threshold":  ref("Threshold", reflect.TypeFor[Threshold](), `{channel: 1}`, `{}`, `{percent: 101}`, `x`),
	"Repeat":     ref("Repeat", reflect.TypeFor[Repeat]()),
	"Assert":     ref("Assert", reflect.TypeFor[Assert]()),
	"RSSGrowth":  ref("RSSGrowth", reflect.TypeFor[RSSGrowth]()),
	"Wait":       ref("Wait", reflect.TypeFor[Wait]()),
	"Shot":       ref("Shot", reflect.TypeFor[Shot]()),
	"Scenario[]": list("Scenario", reflect.TypeFor[[]Scenario](), `[]`),
	"Step[]":     list("Step", reflect.TypeFor[[]Step](), `[{key: x}]`, `[]`, `x`),
}
