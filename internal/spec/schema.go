package spec

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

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
