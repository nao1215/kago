package spec

import (
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/nao1215/kago/internal/driver"
)

// varName is the spelling of a var's name.
var varName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// maxInteger bounds a var's value and an integer in an expression, so no sum
// of an expression's terms overflows.
const maxInteger = math.MaxInt32

// Var is the value of one name of vars: one integer for every display, or an
// integer for each display it names.
type Var struct {
	// value is the integer of every display; unused when displays is set.
	value int
	// displays holds the integer of each display; nil when value serves every display.
	displays map[driver.Display]int
}

var varType = reflect.TypeFor[Var]()

// on returns the var's value on display.
func (v Var) on(display driver.Display) (int, bool) {
	if v.displays == nil {
		return v.value, true
	}
	value, ok := v.displays[display]
	return value, ok
}

// named lists the displays the var gives a value for, in driver.Displays order.
func (v Var) named() []string {
	var names []string
	for _, d := range driver.Displays {
		if _, ok := v.displays[d]; ok {
			names = append(names, string(d))
		}
	}
	return names
}

// displayNames lists every display key, in driver.Displays order.
func displayNames() string {
	names := make([]string, len(driver.Displays))
	for i, d := range driver.Displays {
		names[i] = string(d)
	}
	return strings.Join(names, ", ")
}

// decodeVar reads an integer, or a mapping of display keys to integers.
func decodeVar(node ast.Node) (Var, error) {
	if node.Type() == ast.IntegerType {
		value, err := decodeInteger(node)
		return Var{value: value}, err
	}
	mapping, ok := node.(ast.MapNode)
	if !ok {
		return Var{}, nodeError(node, "expected an integer or a mapping of displays (%s) to integers", displayNames())
	}
	v := Var{displays: map[driver.Display]int{}}
	for it := mapping.MapRange(); it.Next(); {
		key, ok := it.Key().(*ast.StringNode)
		if !ok || !slices.Contains(driver.Displays, driver.Display(key.Value)) {
			return Var{}, nodeError(it.Key(), "unknown display %q (want %s)", it.Key().GetToken().Value, displayNames())
		}
		if _, seen := v.displays[driver.Display(key.Value)]; seen {
			return Var{}, nodeError(key, "duplicate key %q", key.Value)
		}
		value, err := decodeInteger(it.Value())
		if err != nil {
			return Var{}, err
		}
		v.displays[driver.Display(key.Value)] = value
	}
	if len(v.displays) == 0 {
		return Var{}, nodeError(node, "a var's mapping names no display; write an integer or values for %s", displayNames())
	}
	return v, nil
}

// decodeInteger reads an integer within maxInteger of zero.
func decodeInteger(node ast.Node) (int, error) {
	var value int
	if err := decodeScalar(node, reflect.ValueOf(&value).Elem()); err != nil {
		return 0, err
	}
	if value < -maxInteger || value > maxInteger {
		return 0, nodeError(node, "%d exceeds %d", value, maxInteger)
	}
	return value, nil
}

// checkVarNames rejects a var name that is not an identifier or that is a
// built-in variable.
func checkVarNames(v reflect.Value) error {
	for _, key := range v.MapKeys() {
		name := key.String()
		if !varName.MatchString(name) {
			return fmt.Errorf("invalid var name %q: use letters, digits and _, not starting with a digit", name)
		}
		if slices.Contains(builtins, name) {
			return fmt.Errorf("var %s is a built-in variable; choose another name", name)
		}
	}
	return nil
}

// predefine decodes the root's vars and the file vars_from names before the
// rest of the spec, so a text field naming a var can say that vars do not
// expand in text. It returns the vars of the file.
func (d *decoder) predefine(path string, root ast.Node) (map[string]Var, error) {
	inline := map[string]Var{}
	if node := mappingValue(root, "vars"); node != nil {
		value := reflect.ValueOf(&inline).Elem()
		if err := d.node(node, value); err != nil {
			return nil, err
		}
		if err := checkValue(wordOf("vars"), node, value); err != nil {
			return nil, err
		}
	}
	shared := map[string]Var{}
	if node := mappingValue(root, "vars_from"); node != nil {
		var from string
		if err := decodeScalar(node, reflect.ValueOf(&from).Elem()); err != nil {
			return nil, err
		}
		var err error
		if shared, err = readVars(path, from); err != nil {
			return nil, nodeError(node, "vars_from %v", err)
		}
	}
	d.vars = map[string]bool{}
	for name := range inline {
		d.vars[name] = true
	}
	for name := range shared {
		if d.vars[name] {
			return nil, nodeError(mappingValue(root, "vars_from"), "var %s is defined both in vars and in vars_from; define it once", name)
		}
		d.vars[name] = true
	}
	return shared, nil
}

// readVars reads the vars file from names, resolved relative to the directory
// of the spec at path unless absolute. Errors start with the file as written
// and the line in it.
func readVars(path, from string) (map[string]Var, error) {
	file, err := resolvers["spec_file"](NewVariables("", path, "")[builtinSpecdir], from)
	if err == nil {
		err = readable(file)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", from, err)
	}
	data, err := readSpec(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", from, err)
	}
	tree, err := parser.ParseBytes(data, 0)
	if err != nil {
		return nil, sourceError(from, err)
	}
	if len(tree.Docs) != 1 || tree.Docs[0].Body == nil {
		return nil, fmt.Errorf("%s:1: expected one mapping of var names to values", from)
	}
	vars := map[string]Var{}
	value := reflect.ValueOf(&vars).Elem()
	d := decoder{lines: map[uintptr]int{}}
	if err := d.node(tree.Docs[0].Body, value); err != nil {
		return nil, fmt.Errorf("%s:%w", from, err)
	}
	if err := checkValue(wordOf("vars"), tree.Docs[0].Body, value); err != nil {
		return nil, fmt.Errorf("%s:%w", from, err)
	}
	return vars, nil
}

// lookupVar returns the var name defines, inline or in vars_from.
func (s *Spec) lookupVar(name string) (Var, bool) {
	if v, ok := s.Vars[name]; ok {
		return v, true
	}
	v, ok := s.shared[name]
	return v, ok
}

// varSet holds the name of every var.
func (s *Spec) varSet() map[string]bool {
	names := map[string]bool{}
	for _, vars := range []map[string]Var{s.Vars, s.shared} {
		for name := range vars {
			names[name] = true
		}
	}
	return names
}

// varNames lists the names of every var, sorted, for messages.
func (s *Spec) varNames() string {
	var names []string
	for name := range s.varSet() {
		names = append(names, name)
	}
	if len(names) == 0 {
		return "no vars are defined"
	}
	sort.Strings(names)
	return "defined: " + strings.Join(names, ", ")
}
