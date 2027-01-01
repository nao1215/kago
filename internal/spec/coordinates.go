package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"

	"github.com/nao1215/kago/internal/gui"
)

var coordinateType = reflect.TypeFor[Coordinate]()

// Coordinate is one value of click, move, drag, wheel or a mask rectangle:
// an integer, or an expression of integers and ${name} vars joined by + and -.
type Coordinate struct {
	// Value is the written integer, or the expression's value once known.
	Value int
	// Expression is the text of a coordinate written as a string; empty for an integer.
	Expression string
	// evaluated reports an expression whose Value is known: one without vars,
	// or one evaluated for a display.
	evaluated bool
}

// known reports whether Value holds the coordinate's value.
func (c Coordinate) known() bool { return c.Expression == "" || c.evaluated }

// MarshalJSON writes an integer as a number and an expression as written.
func (c Coordinate) MarshalJSON() ([]byte, error) {
	if c.Expression != "" {
		return json.Marshal(c.Expression)
	}
	return json.Marshal(c.Value)
}

// UnmarshalJSON reads what MarshalJSON writes, so report.json decodes into Result.
func (c *Coordinate) UnmarshalJSON(data []byte) error {
	var text string
	if json.Unmarshal(data, &text) != nil {
		*c = Coordinate{}
		return json.Unmarshal(data, &c.Value)
	}
	parsed, err := parseCoordinate(text)
	if err != nil {
		return err
	}
	*c = parsed
	return nil
}

// Rectangles lists [x, y, width, height] client rectangles.
type Rectangles [][]Coordinate

// Ints returns the rectangles' values; every coordinate must be known.
func (r Rectangles) Ints() [][]int {
	if r == nil {
		return nil
	}
	out := make([][]int, len(r))
	for i, rect := range r {
		out[i] = ints(rect)
	}
	return out
}

// ints returns the values of coordinates.
func ints(coordinates []Coordinate) []int {
	if coordinates == nil {
		return nil
	}
	out := make([]int, len(coordinates))
	for i, c := range coordinates {
		out[i] = c.Value
	}
	return out
}

// term is one operand of an expression: an integer or a var's name, and its sign.
type term struct {
	negative bool
	number   int
	name     string
}

var termPattern = regexp.MustCompile(`^(?:([0-9]+)|\$\{([a-zA-Z_][a-zA-Z0-9_]*)\})`)

// expressionPattern is the JSON Schema spelling of an expression.
const expressionPattern = `^\s*([0-9]+|\$\{[a-zA-Z_][a-zA-Z0-9_]*\})(\s*[-+]\s*([0-9]+|\$\{[a-zA-Z_][a-zA-Z0-9_]*\}))*\s*$`

// parseTerms reads term (('+'|'-') term)*, with spaces around each.
func parseTerms(text string) ([]term, error) {
	invalid := fmt.Errorf("invalid coordinate %q: write integers and ${name} vars joined by + or -, such as \"${top} + 12\"", text)
	var terms []term
	rest, negative := strings.TrimSpace(text), false
	for {
		m := termPattern.FindStringSubmatch(rest)
		if m == nil {
			return nil, invalid
		}
		t := term{negative: negative, name: m[2]}
		if m[1] != "" {
			n, err := strconv.Atoi(m[1])
			if err != nil || n > maxInteger {
				return nil, fmt.Errorf("invalid coordinate %q: %s exceeds %d", text, m[1], maxInteger)
			}
			t.number = n
		}
		terms = append(terms, t)
		rest = strings.TrimSpace(rest[len(m[0]):])
		if rest == "" {
			return terms, nil
		}
		if rest[0] != '+' && rest[0] != '-' {
			return nil, invalid
		}
		negative = rest[0] == '-'
		rest = strings.TrimSpace(rest[1:])
	}
}

// parseCoordinate reads an expression; one without vars is known at once.
func parseCoordinate(text string) (Coordinate, error) {
	terms, err := parseTerms(text)
	if err != nil {
		return Coordinate{}, err
	}
	c := Coordinate{Expression: text}
	err = c.evaluate(terms, func(string) (int, error) { return 0, errNeedsVars })
	if errors.Is(err, errNeedsVars) {
		return Coordinate{Expression: text}, nil
	}
	return c, err
}

// errNeedsVars marks an expression whose value depends on a var.
var errNeedsVars = errors.New("the expression references a var")

// evaluate sums the terms, reading each var's value with lookup.
func (c *Coordinate) evaluate(terms []term, lookup func(name string) (int, error)) error {
	sum := 0
	for _, t := range terms {
		value := t.number
		if t.name != "" {
			var err error
			if value, err = lookup(t.name); err != nil {
				return err
			}
		}
		if t.negative {
			value = -value
		}
		sum += value
	}
	c.Value, c.evaluated = sum, true
	return nil
}

// decodeCoordinate reads an integer, or a string expression.
func decodeCoordinate(node ast.Node) (Coordinate, error) {
	if node.Type() == ast.IntegerType {
		var value int
		err := decodeScalar(node, reflect.ValueOf(&value).Elem())
		return Coordinate{Value: value}, err
	}
	if node.Type() != ast.StringType {
		return Coordinate{}, nodeError(node, "expected an integer or a string expression such as \"${top} + 12\"")
	}
	var text string
	if err := decodeScalar(node, reflect.ValueOf(&text).Elem()); err != nil {
		return Coordinate{}, err
	}
	c, err := parseCoordinate(text)
	if err != nil {
		return Coordinate{}, nodeError(node, "%v", err)
	}
	return c, nil
}

// pointerKinds maps each pointer action's key to its input.
var pointerKinds = map[string]gui.InputKind{"click": gui.Click, "move": gui.Move, "drag": gui.Drag, "wheel": gui.Wheel}

// pointerAction returns the key and coordinates of the step's pointer action, or "".
func (s Step) pointerAction() (string, []Coordinate) {
	for key, p := range map[string][]Coordinate{"click": s.Click, "move": s.Move, "drag": s.Drag, "wheel": s.Wheel} {
		if p != nil {
			return key, p
		}
	}
	return "", nil
}

// coordinateKey is one coordinate key of a spec as written: its values and
// the object an error about them is located at.
type coordinateKey struct {
	// key is click, move, drag, wheel or masks.
	key string
	// kind names the key's value contract in the kind table.
	kind string
	// lists holds the coordinates: one list for an input, one per mask rectangle.
	lists [][]Coordinate
	// value is the key's field, as the kind's check takes it.
	value any
	// owner is the decoded object errors are located at.
	owner any
	// size is the client size an input to the subject must stay inside; nil otherwise.
	size    []int
	resized bool
}

// check applies the checks an integer in the key's place gets.
func (k coordinateKey) check() error {
	if err := kinds[k.kind].check(reflect.ValueOf(k.value)); err != nil {
		return err
	}
	if k.size != nil {
		return validatePoints(k.lists[0], k.size, k.resized)
	}
	return nil
}

// masksKey is the masks key of the object owner.
func masksKey(masks Rectangles, owner any) coordinateKey {
	return coordinateKey{key: "masks", kind: "rectangles", lists: masks, value: masks, owner: owner}
}

// eachCoordinateKey visits every coordinate key of the spec; an error of a
// scenario starts with its name, as validation's errors do.
func (s *Spec) eachCoordinateKey(visit func(coordinateKey) error) error {
	if s.Settling.Masks != nil {
		if err := visit(masksKey(s.Settling.Masks, &s.Settling)); err != nil {
			return err
		}
	}
	for i := range s.Scenarios {
		scenario := &s.Scenarios[i]
		var err error
		if scenario.Settling != nil && scenario.Settling.Masks != nil {
			err = visit(masksKey(scenario.Settling.Masks, scenario.Settling))
		}
		initial := s.Resolve(*scenario).App.Size
		for step, size := range sizedSteps(scenario.Steps, initial) {
			for _, k := range step.coordinateKeys(size) {
				k.resized = [2]int(size) != [2]int(initial)
				if err == nil {
					err = visit(k)
				}
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", scenario.Name, err)
		}
	}
	return nil
}

// coordinateKeys lists the coordinate keys of the step: its pointer input
// and the masks of its wait, its record's until and its shot.
func (s *Step) coordinateKeys(size []int) []coordinateKey {
	var keys []coordinateKey
	if key, points := s.pointerAction(); key != "" {
		k := coordinateKey{key: key, kind: wordOf(key).Kind, lists: [][]Coordinate{points}, value: points, owner: s}
		// An active window has its own size, which the driver checks.
		if s.Window != gui.Active {
			k.size = size
		}
		keys = append(keys, k)
	}
	for _, w := range []*Wait{s.Wait, s.until()} {
		if w != nil && w.Masks != nil {
			keys = append(keys, masksKey(w.Masks, w))
		}
	}
	for _, capture := range []*Shot{s.Shot, (*Shot)(s.Remember)} {
		if capture != nil && capture.Masks != nil {
			keys = append(keys, masksKey(capture.Masks, capture))
		}
	}
	return keys
}

// checkVarReferences rejects an expression that references a name no var defines.
func (s *Spec) checkVarReferences() error {
	return s.eachCoordinateKey(func(k coordinateKey) error {
		for _, list := range k.lists {
			for _, c := range list {
				if c.known() {
					continue
				}
				terms, err := parseTerms(c.Expression)
				if err != nil {
					return at(k.owner, fmt.Errorf("%s: %w", k.key, err))
				}
				for _, t := range terms {
					if _, ok := s.lookupVar(t.name); t.name != "" && !ok {
						return at(k.owner, fmt.Errorf("%s: %q references ${%s}, which no var defines (%s)", k.key, c.Expression, t.name, s.varNames()))
					}
				}
			}
		}
		return nil
	})
}

// evaluate gives every expression its value on display, and checks each key
// holding one as integers written in its place are checked.
func (s *Spec) evaluate(display gui.Display) error {
	return s.eachCoordinateKey(func(k coordinateKey) error {
		used := map[string]int{}
		lookup := func(name string) (int, error) {
			v, _ := s.lookupVar(name)
			value, ok := v.on(display)
			if !ok {
				return 0, fmt.Errorf("var %s has no value for display %s (it has values for %s)", name, display, strings.Join(v.named(), ", "))
			}
			used[name] = value
			return value, nil
		}
		expressions := false
		for _, list := range k.lists {
			for i := range list {
				c := &list[i]
				if c.Expression == "" {
					continue
				}
				expressions = true
				terms, err := parseTerms(c.Expression)
				if err == nil {
					err = c.evaluate(terms, lookup)
				}
				if err != nil {
					return at(k.owner, fmt.Errorf("%s: %q: %w", k.key, c.Expression, err))
				}
			}
		}
		if !expressions {
			return nil
		}
		if err := k.check(); err != nil {
			return at(k.owner, fmt.Errorf("%s: %s is %s on display %s%s: %w", k.key, spelled(k.lists, k.key == "masks", false), spelled(k.lists, k.key == "masks", true), display, usedVars(used), err))
		}
		return nil
	})
}

// spelled prints coordinate lists as written, or with every value; nested
// prints the list of rectangles of masks.
func spelled(lists [][]Coordinate, nested, values bool) string {
	parts := make([]string, len(lists))
	for i, list := range lists {
		items := make([]string, len(list))
		for j, c := range list {
			items[j] = strconv.Itoa(c.Value)
			if !values && c.Expression != "" {
				items[j] = strconv.Quote(c.Expression)
			}
		}
		parts[i] = "[" + strings.Join(items, ", ") + "]"
	}
	if !nested {
		return parts[0]
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// usedVars prints the vars an evaluation read and their values, sorted by name.
func usedVars(used map[string]int) string {
	if len(used) == 0 {
		return ""
	}
	names := make([]string, 0, len(used))
	for name := range used {
		names = append(names, name)
	}
	sort.Strings(names)
	for i, name := range names {
		names[i] = fmt.Sprintf("%s = %d", name, used[name])
	}
	return " (" + strings.Join(names, ", ") + ")"
}

// validatePoints keeps every known input position inside the client area of
// size; a wheel's third value counts notches.
func validatePoints(points []Coordinate, size []int, resized bool) error {
	n := len(points)
	if n == 3 {
		n = 2
	}
	for i := range n {
		if points[i].known() && points[i].Value >= size[i%2] {
			source := "app.size"
			if resized {
				source = "resize"
			}
			return fmt.Errorf("input coordinate outside client area: %s %d is not below %s [%d, %d]", [2]string{"x", "y"}[i%2], points[i].Value, source, size[0], size[1])
		}
	}
	return nil
}

// validateSizes checks known coordinates on every pass and ensures a
// repeated subject shot always describes one size of approved image.
func validateSizes(steps []Step, initial []int) error {
	shots := map[string][2]int{}
	for step, size := range sizedSteps(steps, initial) {
		if step.Window == gui.Active {
			continue
		}
		if key, points := step.pointerAction(); key != "" {
			if err := validatePoints(points, size, [2]int(size) != [2]int(initial)); err != nil {
				return at(step, err)
			}
		}
		if shot := step.Shot; shot != nil {
			if prev, seen := shots[shot.Name]; seen && prev != [2]int(size) {
				return at(step, fmt.Errorf("repeated shot %s has multiple client sizes: %v and %v", shot.Name, prev, size))
			}
			shots[shot.Name] = [2]int(size)
		}
	}
	return nil
}
