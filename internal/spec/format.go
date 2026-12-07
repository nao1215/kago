package spec

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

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

// scalar is a string printed plain or as a block literal where YAML reads it
// back unchanged, and double-quoted otherwise, so control characters and
// surrounding whitespace survive.
type scalar string

// MarshalYAML lets go-yaml print text in context when that spelling reads
// back as the same string, and double-quotes it otherwise.
func (s scalar) MarshalYAML() (any, error) {
	if plainScalar(string(s)) {
		return string(s), nil
	}
	return quoted(s), nil
}

type quoted string

// MarshalYAML double-quotes the text with JSON escapes.
func (s quoted) MarshalYAML() ([]byte, error) { return json.Marshal(string(s)) }

// plainScalar reports whether go-yaml's own spelling of text reads back
// unchanged and text holds no control character other than a newline.
func plainScalar(text string) bool {
	for _, r := range text {
		if r != '\n' && (r < ' ' || r == 0x7f || r == '\u2028' || r == '\u2029' || r == '\u0085') {
			return false
		}
	}
	data, err := yaml.Marshal(text)
	if err != nil {
		return false
	}
	var back string
	return yaml.Unmarshal(data, &back) == nil && back == text
}

// blockMap prints a string map in block style with sorted keys; a key that
// cannot be printed plainly makes the whole map a quoted flow mapping.
func blockMap(m map[string]string) any {
	keys := make([]string, 0, len(m))
	for key := range m {
		if !plainScalar(key) || strings.Contains(key, "\n") {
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
