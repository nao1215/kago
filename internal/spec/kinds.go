package spec

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/nao1215/kago/internal/driver"
)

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
	if class, ok := schema["type"].(string); ok {
		return class
	}
	if schema["$ref"] != nil {
		return "object"
	}
	if alternatives, ok := schema["oneOf"].([]any); ok {
		if first, ok := alternatives[0].(map[string]any); ok {
			return jsonClass(first)
		}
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

// removable is an object a scenario may also write as false, to remove the
// suite's value; offValues builds the decoded value of that false.
func removable(name string, t reflect.Type, samples ...string) kind {
	return kind{goType: t, schema: shape(map[string]any{"oneOf": []any{map[string]any{"$ref": "#/$defs/" + name}, map[string]any{"const": false}}}), samples: samples}
}

// offValues builds, for each removable kind, the value a written false decodes to.
var offValues = map[string]func() reflect.Value{
	"Idle": func() reflect.Value { return reflect.ValueOf(&Idle{off: true}) },
	"Quit": func() reflect.Value { return reflect.ValueOf(&Quit{off: true}) },
}

func list(elem string, t reflect.Type, samples ...string) kind {
	return kind{goType: t, schema: shape(map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"$ref": "#/$defs/" + elem}}), check: nonempty, samples: samples}
}

func integers(n int, items ...map[string]any) map[string]any {
	return map[string]any{"type": "array", "minItems": n, "maxItems": n, "items": map[string]any{"type": "integer"}, "prefixItems": items}
}

// coordinateSchema accepts n coordinates, each an integer or an expression
// string; the bounds of items apply to the integers.
func coordinateSchema(n int, items ...map[string]any) map[string]any {
	schema := integers(n, items...)
	schema["items"] = map[string]any{"oneOf": []any{map[string]any{"type": "integer"}, map[string]any{"type": "string", "pattern": expressionPattern}}}
	return schema
}

// varsSchema is a mapping of var names to an integer or to integers by display.
func varsSchema() map[string]any {
	limit := map[string]any{"type": "integer", "minimum": -maxInteger, "maximum": maxInteger}
	displays := map[string]any{}
	for _, d := range driver.Displays {
		displays[string(d)] = limit
	}
	perDisplay := map[string]any{"type": "object", "minProperties": 1, "additionalProperties": false, "properties": displays}
	names := map[string]any{"pattern": varName.String(), "not": map[string]any{"enum": builtins}}
	return map[string]any{"type": "object", "propertyNames": names, "additionalProperties": map[string]any{"oneOf": []any{limit, perDisplay}}}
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
		seen := map[driver.Modifier]bool{}
		for i := range v.Len() {
			name := v.Index(i).String()
			if !in(names, name) {
				return fmt.Errorf("expected a modifier from %s", strings.Join(names, ", "))
			}
			mod := driver.Modifier(name).Resolve(thisHost.goos)
			if seen[mod] {
				return fmt.Errorf("duplicate modifier %q", mod)
			}
			seen[mod] = true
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

// coordinates requires n coordinates whose first positions values are client
// coordinates; an expression's value is checked once it is known.
func coordinates(n, positions int) func(reflect.Value) error {
	return func(v reflect.Value) error {
		points, ok := v.Interface().([]Coordinate)
		if !ok || len(points) != n {
			return fmt.Errorf("expected %d integers", n)
		}
		for _, p := range points[:positions] {
			if p.known() && p.Value < 0 {
				return fmt.Errorf("coordinates must not be negative")
			}
		}
		return nil
	}
}

var (
	stringType  = reflect.TypeFor[string]()
	intsType    = reflect.TypeFor[[]int]()
	pointsType  = reflect.TypeFor[[]Coordinate]()
	stringsType = reflect.TypeFor[map[string]string]()
	pathsType   = reflect.TypeFor[[]string]()
	boolType    = reflect.TypeFor[bool]()
)

var kinds = map[string]kind{
	"version": {stringType, shape(map[string]any{"enum": []any{"1", 1}}), func(v reflect.Value) error {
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
	"pixels": enum(pixelConditions, `unchanged`, `changed`, `''`),
	"window": enum(driver.Windows, `subject`, `active`, `focused`, `''`),
	"button": enum(driver.Buttons, `left`, `right`, `middle`, `wheel-up`, `''`),
	"chord": {stringType, shape(map[string]any{"type": "string"}), func(v reflect.Value) error {
		_, err := driver.ParseChord(v.String())
		return err
	}, []string{`ctrl-a`, `cmdorctrl-shift-n`, `'-'`, `enter`, `A`, `ctrl+a`, `ctrl-`, `Escape`, `''`}},
	"modifiers":     modifiers(`[ctrl]`, `[cmdorctrl, shift]`, `[ctrl, shift, alt, super]`, `[banana]`, `[Ctrl]`, `[]`, `[ctrl, ctrl]`, `[1]`, `ctrl`),
	"strings":       {stringsType, shape(map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}), nil, []string{`{A: b}`, `{}`, `{A: 1}`, `[a]`}},
	"workdir_file":  {stringType, shape(map[string]any{"type": "string"}), checkPath("workdir_file"), []string{`a.txt`, `'${workdir}/a'`, `../a`, `/abs`, `a/../../b`, `'${workdir}/../a'`, `'$${workdir}/a'`}},
	"workdir_files": {pathsType, shape(map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "string"}}), checkPaths, []string{`[a.txt]`, `[a, 'b c']`, `[]`, `[../a]`, `a.txt`}},
	"spec_file":     {stringType, shape(map[string]any{"type": "string"}), nil, []string{`setup.txt`, `/abs`, `../a`}},
	"dir":           {stringType, shape(map[string]any{"type": "string"}), checkPath("dir"), []string{`sub`, `/abs`, `../a`, `'${workdir}'`, `'.'`}},
	"size":          {intsType, shape(integers(2, map[string]any{"minimum": 1, "maximum": driver.MaxSide}, map[string]any{"minimum": 1, "maximum": driver.MaxSide})), checkSize, []string{`[1, 1]`, `[8192, 3906]`, `[0, 1]`, `[8193, 1]`, `[8192, 8192]`, `[1]`}},
	"point":         {pointsType, shape(coordinateSchema(2, atLeast(0), atLeast(0))), coordinates(2, 2), []string{`[0, 0]`, `[-1, 0]`, `[1]`, `[1, 2, 3]`, `[0, '1 + 2']`, `[0, '1 - 2']`, `[0, '${a}']`, `[0, '1 +']`, `[0, x]`, `[0, 1.5]`}},
	"drag":          {pointsType, shape(coordinateSchema(4, atLeast(0), atLeast(0), atLeast(0), atLeast(0))), coordinates(4, 4), []string{`[0, 0, 1, 1]`, `[0, 0, -1, 1]`, `[0, 0, 1]`, `[0, 0, 1, '2 - 1']`}},
	"wheel":         {pointsType, shape(coordinateSchema(3, atLeast(0), atLeast(0), map[string]any{"minimum": -maxNotches, "maximum": maxNotches})), checkWheel, []string{`[0, 0, 1]`, `[0, 0, -1000]`, `[0, 0, 1001]`, `[-1, 0, 1]`, `[0, 0]`, `[0, 0, '1000 + 1']`}},
	"rectangles": {reflect.TypeFor[Rectangles](), shape(map[string]any{"type": "array", "items": coordinateSchema(4, atLeast(0), atLeast(0), atLeast(1), atLeast(1))}), func(v reflect.Value) error {
		masks, ok := v.Interface().(Rectangles)
		if !ok {
			return fmt.Errorf("rectangles: %s is not Rectangles", v.Type())
		}
		return checkRectangles(masks)
	}, []string{`[[0, 0, 1, 1]]`, `[]`, `[[0, 0, 0, 1]]`, `[[-1, 0, 1, 1]]`, `[[0, 0, 1]]`, `[[0, 0, '2 - 1', 1]]`, `[[0, 0, '1 - 1', 1]]`}},
	"vars":     {reflect.TypeFor[map[string]Var](), varsSchema, checkVarNames, []string{`{a: 1}`, `{a: -1}`, `{a: {wayland: 1, windows: 2}}`, `{a: {}}`, `{a: {mac: 1}}`, `{workdir: 1}`, `{1a: 1}`, `{a: x}`, `{a: 2147483648}`, `[a]`}},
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
	"Idle":       removable("Idle", reflect.TypeFor[Idle](), `{file: idle}`, `false`, `true`, `{}`, `x`),
	"Quit":       removable("Quit", reflect.TypeFor[Quit](), `{file: quit}`, `false`, `true`, `{}`, `x`),
	"Fixture[]":  list("Fixture", reflect.TypeFor[[]Fixture](), `[{path: a}]`, `[]`, `x`),
	"Settling":   ref("Settling", reflect.TypeFor[Settling](), `{}`, `{timeout: 1s}`, `{stable_for: 2s, timeout: 1s}`, `x`),
	"Threshold":  ref("Threshold", reflect.TypeFor[Threshold](), `{channel: 1}`, `{}`, `{percent: 101}`, `x`),
	"Repeat":     ref("Repeat", reflect.TypeFor[Repeat]()),
	"Assert":     ref("Assert", reflect.TypeFor[Assert]()),
	"RSSGrowth":  ref("RSSGrowth", reflect.TypeFor[RSSGrowth]()),
	"Record":     ref("Record", reflect.TypeFor[Record](), `x`, `{name: x}`, `A-b`, `''`, `{}`, `.a`, `1`),
	"Wait":       ref("Wait", reflect.TypeFor[Wait]()),
	"Until":      ref("Until", reflect.TypeFor[Until]()),
	"Shot":       ref("Shot", reflect.TypeFor[Shot]()),
	"Restart":    ref("Restart", reflect.TypeFor[Restart](), `{}`, `{now: true}`, `true`, `x`),
	"Exec":       ref("Exec", reflect.TypeFor[Exec](), `rm a.txt`, `{command: 'touch a.txt', timeout: 1s}`, `{command: 'chmod 000 a'}`, `{}`, `{shell: true}`, `[x]`),
	"Clipboard":  ref("Clipboard", reflect.TypeFor[Clipboard](), `{text: hello}`, `{image: owl.png}`, `{files: [a.txt]}`, `{}`, `{text: a, image: b.png}`, `hello`),
	"Scenario[]": list("Scenario", reflect.TypeFor[[]Scenario](), `[]`),
	"Step[]":     list("Step", reflect.TypeFor[[]Step](), `[{key: x}]`, `[]`, `x`),
	"Burst[]":    list("Burst", reflect.TypeFor[[]Burst](), `[{key: x}, {click: [1, 1]}]`, `[]`, `[{shot: x}]`, `x`),
}

// checkPaths applies the rule of a workdir_file to each path of a list.
func checkPaths(v reflect.Value) error {
	if v.Len() == 0 {
		return fmt.Errorf("must name at least one file")
	}
	for i := range v.Len() {
		if err := checkPath("workdir_file")(v.Index(i)); err != nil {
			return err
		}
	}
	return nil
}

func checkIdentifier(v reflect.Value) error {
	if !safeName.MatchString(v.String()) {
		return fmt.Errorf("invalid name %q: use letters, digits, '_', '.' and '-', starting with a letter or digit", v.String())
	}
	return nil
}

func checkSize(v reflect.Value) error {
	size, ok := v.Interface().([]int)
	if !ok || len(size) != 2 || driver.CheckSize(size[0], size[1]) != nil {
		return fmt.Errorf("app.size requires dimensions in 1..%d and at most %d pixels", driver.MaxSide, driver.MaxPixels)
	}
	return nil
}

func checkWheel(v reflect.Value) error {
	if err := coordinates(3, 2)(v); err != nil {
		return err
	}
	if n, ok := v.Index(2).Interface().(Coordinate); ok && n.known() && (n.Value < -maxNotches || n.Value > maxNotches) {
		return fmt.Errorf("wheel notches exceed 1000")
	}
	return nil
}

// CheckComparison rejects a channel delta, percentage or mask a spec could not
// hold, with the messages decoding reports for them.
func CheckComparison(channel int, percent float64, masks [][]int) error {
	return errors.Join(checkChannel(channel), checkPercent(percent), validateMasks(masks))
}

func checkChannel(channel int) error {
	if channel < 0 || channel > 255 {
		return fmt.Errorf("must be in 0..255")
	}
	return nil
}

func checkPercent(percent float64) error {
	if !(percent >= 0 && percent <= 100) {
		return fmt.Errorf("must be in 0..100")
	}
	return nil
}

// errMask rejects a mask rectangle that cannot hold.
var errMask = errors.New("mask requires nonnegative x,y and positive width,height")

func validateMasks(masks [][]int) error {
	for _, r := range masks {
		if len(r) != 4 || r[0] < 0 || r[1] < 0 || r[2] <= 0 || r[3] <= 0 {
			return errMask
		}
	}
	return nil
}

// checkRectangles is validateMasks for written rectangles; an expression's
// value is checked once it is known.
func checkRectangles(masks Rectangles) error {
	for _, r := range masks {
		if len(r) != 4 {
			return errMask
		}
		for i, c := range r {
			if c.known() && (c.Value < 0 || i >= 2 && c.Value == 0) {
				return errMask
			}
		}
	}
	return nil
}
