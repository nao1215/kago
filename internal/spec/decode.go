package spec

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
)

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
type decoder struct {
	// lines maps the address of each decoded object to its line.
	lines map[uintptr]int
	// vars holds the names of the spec's vars, for the messages of text fields.
	vars map[string]bool
}

func (d decoder) node(node ast.Node, dst reflect.Value) error {
	if dst.Kind() == reflect.Pointer {
		dst.Set(reflect.New(dst.Type().Elem()))
		return d.node(node, dst.Elem())
	}
	switch dst.Type() {
	case coordinateType:
		c, err := decodeCoordinate(node)
		dst.Set(reflect.ValueOf(c))
		return err
	case varType:
		v, err := decodeVar(node)
		dst.Set(reflect.ValueOf(v))
		return err
	}
	if dst.Type() == durationType {
		var text string
		if err := decodeScalar(node, reflect.ValueOf(&text).Elem()); err != nil {
			return err
		}
		d, err := parseDuration(text)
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
	d.lines[dst.Addr().Pointer()] = node.GetToken().Position.Line
	scope := dst.Type().Name()
	if node.Type() == ast.StringType {
		if word := shorthand(scope); word != nil {
			field := dst.FieldByName(word.Bindings[scope])
			if err := d.node(node, field); err != nil {
				return err
			}
			if err := checkValue(*word, node, field); err != nil {
				return err
			}
			return checkExpansions(scope, dst, map[string]ast.Node{word.Key: node}, d.vars)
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
			return unknownKey(key, scope)
		}
		if seen[key.Value] {
			return nodeError(key, "duplicate key %q", key.Value)
		}
		seen[key.Value] = true
		values[key.Value] = it.Value()
		if err := d.value(word, it.Value(), dst.FieldByName(word.Bindings[scope])); err != nil {
			return err
		}
	}
	if err := checkPresence(node, scope, seen); err != nil {
		return err
	}
	return checkExpansions(scope, dst, values, d.vars)
}

// value decodes the value of one key into field: false for a removable
// object, the number 1 for version, and otherwise the form the key takes.
func (d decoder) value(word Word, node ast.Node, field reflect.Value) error {
	if off, ok := offValues[word.Kind]; ok && node.Type() == ast.BoolType {
		return switchOff(word.Key, node, field, off)
	}
	// atago reads version: 1 as "1"; so does kago.
	if number, ok := node.(*ast.IntegerNode); ok && word.Kind == "version" {
		field.SetString(number.GetToken().Value)
		return checkValue(word, node, field)
	}
	if err := checkShape(word, node, field); err != nil {
		return err
	}
	if err := d.node(node, field); err != nil {
		return err
	}
	if err := checkValue(word, node, field); err != nil {
		return err
	}
	if word.Key == "command" {
		// Validation checks the command against the resolved app and
		// locates its errors at the command's own string.
		d.lines[field.Pointer()] = node.GetToken().Position.Line
	}
	return nil
}

// checkExpansions rejects, in every expanding field of one object, a
// reference to a name no scenario defines. The command is left to validation,
// which knows whether the resolved app runs it through the shell.
func checkExpansions(scope string, dst reflect.Value, values map[string]ast.Node, vars map[string]bool) error {
	for key, node := range values {
		w := wordOf(key)
		// The app's command is checked once merged; a shell expands the
		// references of an exec command run with shell.
		if !w.Expands || key == "command" && (scope == "App" || dst.FieldByName("Shell").Bool()) {
			continue
		}
		field := dst.FieldByName(w.Bindings[scope])
		if field.Kind() == reflect.Pointer {
			field = field.Elem()
		}
		texts := []string{field.String()}
		switch field.Kind() {
		case reflect.Map:
			texts = texts[:0]
			for _, k := range field.MapKeys() {
				texts = append(texts, field.MapIndex(k).String())
			}
		case reflect.Slice:
			texts = texts[:0]
			for i := range field.Len() {
				texts = append(texts, field.Index(i).String())
			}
		}
		for _, text := range texts {
			if err := checkReferences(key, text, vars); err != nil {
				return nodeError(node, "%v", err)
			}
		}
	}
	return nil
}

// unknownKey rejects a key the scope does not bind, naming its replacement
// when v0.2.0 renamed it and the reason when a related scope binds it.
func unknownKey(key *ast.StringNode, scope string) error {
	if replaced := deprecatedKeys[scope][key.Value]; replaced != "" {
		return nodeError(key, "%s", replaced)
	}
	if reason := excluded[scope][key.Value]; reason != "" {
		return nodeError(key, "%s", reason)
	}
	if near := nearest(key.Value, scopeKeys(scope)); near != "" {
		return nodeError(key, "unknown key %q in %s; did you mean %q?", key.Value, scope, near)
	}
	return nodeError(key, "unknown key %q in %s", key.Value, scope)
}

// nearest returns the candidate closest to word when it is a likely typo:
// at most two edits away, and fewer than half of word's letters.
func nearest(word string, candidates []string) string {
	best, bestDistance := "", 3
	for _, c := range candidates {
		if d := editDistance(word, c); d < bestDistance && 2*d < len(word) {
			best, bestDistance = c, d
		}
	}
	return best
}

// editDistance counts the insertions, deletions and substitutions that turn
// a into b.
func editDistance(a, b string) int {
	previous := make([]int, len(b)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(a); i++ {
		current := make([]int, len(b)+1)
		current[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			current[j] = min(previous[j]+1, current[j-1]+1, previous[j-1]+cost)
		}
		previous = current
	}
	return previous[len(b)]
}

// excluded names, by scope, a key of a related scope that does not apply
// there and why.
var excluded = map[string]map[string]string{
	"Until": {"delay": "record.until takes file, screen or pixels; a delay observes no completion"},
}

// switchOff decodes a removable object written as a boolean: false removes
// the suite's value and true is rejected.
func switchOff(key string, node ast.Node, field reflect.Value, off func() reflect.Value) error {
	var written bool
	if err := decodeScalar(node, reflect.ValueOf(&written).Elem()); err != nil {
		return err
	}
	if written {
		return nodeError(node, "%s: true is not a value; write the object, or false to remove the suite's", key)
	}
	field.Set(off())
	return nil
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
	if choices > 0 && selected == 0 && scope == "Wait" && seen["stable_for"] {
		return nodeError(node, "wait.stable_for is how long the condition holds and selects none since v0.2.0; for unchanged pixels write pixels: unchanged beside it")
	}
	if choices > 0 && selected != 1 {
		var found, all []string
		for _, w := range scopeWords(scope) {
			if in(w.Choice, scope) {
				all = append(all, w.Key)
				if seen[w.Key] {
					found = append(found, w.Key)
				}
			}
		}
		if len(found) > 1 {
			return nodeError(node, "%s requires exactly one action or condition, found %s; split them into steps of their own", scope, strings.Join(found, " and "))
		}
		return nodeError(node, "%s requires exactly one action or condition: %s", scope, strings.Join(all, ", "))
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

// located attaches the decoded object an error is about, so the error can
// name the object's source line.
type located struct {
	object uintptr
	err    error
}

// Error returns the cause.
func (l located) Error() string { return l.err.Error() }

// Unwrap returns the cause.
func (l located) Unwrap() error { return l.err }

// at locates err at the decoded object that pointer addresses.
func at(pointer any, err error) error {
	if err == nil {
		return nil
	}
	return located{object: reflect.ValueOf(pointer).Pointer(), err: err}
}

// line returns the source line of the innermost object err is located at, or 1.
func (d decoder) line(err error) int {
	line := 1
	var l located
	for errors.As(err, &l) {
		if n, ok := d.lines[l.object]; ok {
			line = n
		}
		err = l.err
	}
	return line
}

func sourceError(path string, err error) error {
	var located yaml.Error
	if errors.As(err, &located) && located.GetToken() != nil {
		return fmt.Errorf("%s:%d: %w", path, located.GetToken().Position.Line, err)
	}
	return fmt.Errorf("%s:1: %w", path, err)
}
