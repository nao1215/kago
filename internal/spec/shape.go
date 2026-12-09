package spec

import (
	"reflect"
	"strings"

	"github.com/goccy/go-yaml/ast"
)

// shapes are the written forms of the list kinds, for an error that a value
// is not a list.
var shapes = map[string]string{
	"size":       "[width, height]",
	"point":      "[x, y]",
	"drag":       "[x1, y1, x2, y2]",
	"wheel":      "[x, y, notches]",
	"rectangles": "[[x, y, width, height], ...]",
}

// checkShape rejects a value whose YAML form cannot hold field: a scalar or
// a mapping for a list, and a scalar or a list for an object without a
// shorthand. The error names the key and the form it takes, which the
// decoder's own error, a bare "expected sequence", does not.
func checkShape(w Word, node ast.Node, field reflect.Value) error {
	t := field.Type()
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t {
	case coordinateType, durationType, varType:
		return nil
	}
	switch t.Kind() {
	case reflect.Slice:
		if _, ok := node.(*ast.SequenceNode); ok {
			return nil
		}
		form := shapes[w.Kind]
		if form == "" {
			form = "a list"
		}
		return nodeError(node, "%s: expected %s", w.Key, form)
	case reflect.Struct:
		if _, ok := node.(ast.MapNode); ok {
			return nil
		}
		if node.Type() == ast.StringType && shorthand(t.Name()) != nil {
			return nil
		}
		var keys []string
		for _, sw := range scopeWords(t.Name()) {
			keys = append(keys, sw.Key)
		}
		return nodeError(node, "%s: expected a mapping of %s", w.Key, strings.Join(keys, ", "))
	}
	return nil
}
