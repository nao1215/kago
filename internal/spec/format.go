package spec

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/nao1215/kago/internal/driver"
)

// Format prints the canonical mapping form using vocabulary order.
func Format(spec *Spec) ([]byte, error) {
	value, err := canonical(reflect.ValueOf(*spec))
	if err != nil {
		return nil, err
	}
	return yaml.Marshal(value)
}

// FormatResolved prints the spec as each scenario runs: every scenario
// carries its merged app and settling with the defaults written out, the
// private HOME and XDG directories in its env, and the suite threshold with
// its defaults. The output parses to the same behavior.
func FormatResolved(spec *Spec) ([]byte, error) {
	out := *spec
	out.App, out.Settling = App{}, Settling{}
	channel, percent := Thresholds(spec.Threshold, Threshold{})
	out.Threshold = Threshold{Channel: &channel, Percent: &percent}
	out.Scenarios = make([]Scenario, len(spec.Scenarios))
	for i, scenario := range spec.Scenarios {
		r := spec.Resolve(scenario)
		app := resolvedApp(r)
		// The written masks keep their expressions.
		settling := Settling{Masks: overlay(spec.Settling, scenario.Settling).Masks, StableFor: written(r.Settling.Quiet), Timeout: written(r.Settling.Timeout), AfterInput: &r.Settling.AfterInput}
		scenario.App, scenario.Settling = &app, &settling
		out.Scenarios[i] = scenario
	}
	return Format(&out)
}

// resolvedApp is the resolved app with its defaults written out.
func resolvedApp(r Resolved) App {
	app := r.App
	app.Timeout = written(r.Timeout)
	shell := app.RunsInShell()
	app.Shell = &shell
	app.Env = maps.Clone(app.Env)
	if app.Env == nil {
		app.Env = map[string]string{}
	}
	for _, entry := range PrivateHome {
		if _, ok := app.Env[entry.Key]; !ok {
			app.Env[entry.Key] = "${workdir}/" + entry.Dir
		}
	}
	if app.Idle != nil {
		idle := *app.Idle
		idle.Timeout = written(r.Probe.Timeout)
		app.Idle = &idle
	}
	if app.Quit != nil {
		quit := *app.Quit
		quit.Timeout = written(quit.Deadline())
		app.Quit = &quit
	}
	return app
}

// written is a default duration as a spec would spell it.
func written(d time.Duration) Duration { return Duration{text: d.String(), value: d} }

func canonical(value reflect.Value) (any, error) {
	if off, ok := value.Interface().(interface {
		// Off reports a scenario's false that removes the suite's value.
		Off() bool
	}); ok && off.Off() {
		return false, nil
	}
	if value.Kind() == reflect.Pointer {
		return canonical(value.Elem())
	}
	switch v := value.Interface().(type) {
	case Duration:
		return scalar(v.String()), nil
	case Coordinate:
		if v.Expression != "" {
			return scalar(v.Expression), nil
		}
		return v.Value, nil
	case Var:
		return canonicalVar(v), nil
	case map[string]Var:
		return canonicalVars(v), nil
	}
	switch value.Kind() {
	case reflect.Struct:
		result := yaml.MapSlice{}
		for _, w := range scopeWords(value.Type().Name()) {
			field := value.FieldByName(w.Bindings[value.Type().Name()])
			if !field.IsZero() || in(w.Required, value.Type().Name()) {
				v, err := canonical(field)
				if err != nil {
					return nil, err
				}
				result = append(result, yaml.MapItem{Key: w.Key, Value: v})
			}
		}
		return result, nil
	case reflect.Map:
		m, ok := value.Interface().(map[string]string)
		if !ok {
			return nil, fmt.Errorf("format: %s is not a string map", value.Type())
		}
		return blockMap(m), nil
	case reflect.String:
		return scalar(value.String()), nil
	case reflect.Slice:
		result := make([]any, value.Len())
		for i := range result {
			v, err := canonical(value.Index(i))
			if err != nil {
				return nil, err
			}
			result[i] = v
		}
		if numeric(value) {
			return flowSeq(result), nil
		}
		return result, nil
	default:
		return value.Interface(), nil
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

// numeric reports a non-empty slice of integers or coordinates, such as a
// size, a point, a drag or a mask, which reads best on one line.
func numeric(value reflect.Value) bool {
	if value.Len() == 0 {
		return false
	}
	switch value.Type().Elem() {
	case reflect.TypeFor[Coordinate]():
		return true
	}
	switch value.Type().Elem().Kind() {
	case reflect.Int, reflect.Int64, reflect.Int32:
		return true
	}
	return false
}

// flowSeq is a sequence printed on one line, as [640, "${top} + 12"].
type flowSeq []any

// MarshalYAML prints the items as a JSON array, which YAML reads as a flow
// sequence: integers plain and expressions double-quoted.
func (f flowSeq) MarshalYAML() ([]byte, error) {
	items := make([]any, len(f))
	for i, item := range f {
		if s, ok := item.(scalar); ok {
			items[i] = string(s)
			continue
		}
		items[i] = item
	}
	return json.Marshal(items)
}

type flowMap map[string]string

// MarshalYAML quotes every key and value as a JSON object.
func (m flowMap) MarshalYAML() ([]byte, error) { return json.Marshal(map[string]string(m)) }

// canonicalVar prints a var as one integer, or as its displays in
// driver.Displays order.
func canonicalVar(v Var) any {
	if v.displays == nil {
		return v.value
	}
	items := yaml.MapSlice{}
	for _, d := range driver.Displays {
		if value, ok := v.displays[d]; ok {
			items = append(items, yaml.MapItem{Key: string(d), Value: value})
		}
	}
	return items
}

// canonicalVars prints vars sorted by name.
func canonicalVars(vars map[string]Var) yaml.MapSlice {
	names := make([]string, 0, len(vars))
	for name := range vars {
		names = append(names, name)
	}
	sort.Strings(names)
	items := yaml.MapSlice{}
	for _, name := range names {
		items = append(items, yaml.MapItem{Key: name, Value: canonicalVar(vars[name])})
	}
	return items
}
