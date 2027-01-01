package spec

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/nao1215/kago/internal/gui"
)

func TestParseTerms(t *testing.T) {
	for text, want := range map[string][]term{
		"12":                {{number: 12}},
		"${top}":            {{name: "top"}},
		" ${top}+12 ":       {{name: "top"}, {number: 12}},
		"${a} - ${b_2} + 3": {{name: "a"}, {negative: true, name: "b_2"}, {number: 3}},
		"0-0":               {{number: 0}, {negative: true, number: 0}},
	} {
		got, err := parseTerms(text)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: %+v %v", text, got, err)
		}
	}
	for _, text := range []string{"", " ", "-1", "+1", "1 +", "1 + + 2", "${top} * 2", "${env:HOME}", "$top", "${1a}", "${a.b}", "1 2", "$${top}", "1.5", "2147483648", "x"} {
		if _, err := parseTerms(text); err == nil || !strings.Contains(err.Error(), "invalid coordinate") {
			t.Fatalf("%q accepted: %v", text, err)
		}
	}
}

// TestParseTermsProperty evaluates generated expressions to the sum of their terms.
func TestParseTermsProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		vars := map[string]int{"a": rapid.IntRange(-1000, 1000).Draw(t, "a"), "b": rapid.IntRange(-1000, 1000).Draw(t, "b")}
		var text strings.Builder
		want := 0
		for i := range rapid.IntRange(1, 8).Draw(t, "terms") {
			sign := 1
			if i > 0 {
				op := rapid.SampledFrom([]string{"+", "-"}).Draw(t, "op")
				if op == "-" {
					sign = -1
				}
				fmt.Fprintf(&text, "%s%s%s", strings.Repeat(" ", rapid.IntRange(0, 2).Draw(t, "space")), op, strings.Repeat(" ", rapid.IntRange(0, 2).Draw(t, "space")))
			}
			if name := rapid.SampledFrom([]string{"", "a", "b"}).Draw(t, "name"); name != "" {
				text.WriteString("${" + name + "}")
				want += sign * vars[name]
				continue
			}
			n := rapid.IntRange(0, 5000).Draw(t, "number")
			fmt.Fprint(&text, n)
			want += sign * n
		}
		terms, err := parseTerms(text.String())
		if err != nil {
			t.Fatal(err)
		}
		c := Coordinate{Expression: text.String()}
		if err := c.evaluate(terms, func(name string) (int, error) { return vars[name], nil }); err != nil || c.Value != want || !c.known() {
			t.Fatalf("%q = %d, want %d (%v)", text.String(), c.Value, want, err)
		}
	})
}

func TestCoordinateLoad(t *testing.T) {
	source := "version: '1'\napp: {command: app, size: [320, 240]}\nscenarios:\n  - name: s\n    steps:\n      - click: [10, '300 - 100']\n"
	spec, err := Parse("literal.kago.yaml", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if c := spec.Scenarios[0].Steps[0].Click[1]; !c.known() || c.Value != 200 {
		t.Fatalf("an expression without vars is not known at load: %+v", c)
	}
	for name, step := range map[string]string{
		"outside without vars": "click: [10, '200 + 40']",
		"negative mask":        "shot: {name: a, masks: [[0, '1 - 2', 1, 1]]}",
		"notches":              "wheel: [0, 0, '1000 + 1']",
		"not a string or int":  "click: [10, 1.5]",
		"block":                "click: [10, {a: 1}]",
		"too few":              "drag: [0, '${a}', 1]",
	} {
		source := "version: '1'\nvars: {a: 1}\napp: {command: app, size: [320, 240]}\nscenarios: [{name: s, steps: [{" + step + "}]}]\n"
		if _, err := Parse("invalid.kago.yaml", []byte(source)); err == nil {
			t.Fatal(name, "accepted")
		}
	}
}

// evalSpec is a suite whose vars give each display other values.
const evalSpec = `version: '1'
vars:
  top: {x11: 36, wayland: 0}
  far: {x11: 330, wayland: 0, windows: 0}
  gap: 12
app: {command: app, size: [320, 240]}
scenarios:
  - name: s
    steps:
      - STEP
`

func TestCoordinateEvaluate(t *testing.T) {
	for name, test := range map[string]struct {
		step    string
		display gui.Display
		want    string
	}{
		"repeat shrinks":   {step: "repeat: {count: 2, steps: [{burst: [{drag: [0, 0, '${gap}', 0]}]}, {resize: [12, 24]}]}", display: gui.DisplayX11, want: "input coordinate outside client area"},
		"restart restores": {step: "resize: [12, 24]\n      - restart: {}\n      - click: ['${gap}', 0]", display: gui.DisplayX11},
		"remember mask":    {step: "remember: {name: a, masks: [[0, 0, '${top}', 1]]}", display: gui.DisplayWayland, want: "mask requires"},
		"missing display":  {step: "click: [10, '${top} + ${gap}']", display: gui.DisplayWindows, want: `vars.kago.yaml:10: s: click: "${top} + ${gap}": var top has no value for display windows (it has values for x11, wayland)`},
		"outside":          {step: "click: ['${far}', '${gap}']", display: gui.DisplayX11, want: `vars.kago.yaml:10: s: click: ["${far}", "${gap}"] is [330, 12] on display x11 (far = 330, gap = 12): input coordinate outside client area`},
		"negative":         {step: "move: [10, '${top} - 40']", display: gui.DisplayWayland, want: `s: move: [10, "${top} - 40"] is [10, -40] on display wayland (top = 0): coordinates must not be negative`},
		"drag":             {step: "drag: [0, 0, '${far}', 1]", display: gui.DisplayX11, want: "input coordinate outside client area"},
		"notches":          {step: "wheel: [0, 0, '${far} * 4']", display: gui.DisplayX11, want: "invalid coordinate"},
		"wheel notches":    {step: "wheel: [0, 0, '${far} + ${far} + ${far} + ${far}']", display: gui.DisplayX11, want: "(far = 330): wheel notches exceed 1000"},
		"mask width":       {step: "shot: {name: a, masks: [[0, 0, '${top}', 1]]}", display: gui.DisplayWayland, want: `s: masks: [[0, 0, "${top}", 1]] is [[0, 0, 0, 1]] on display wayland (top = 0): mask requires nonnegative x,y and positive width,height`},
		"wait mask":        {step: "wait: {pixels: unchanged, masks: [['${top} - 1', 0, 1, 1]]}", display: gui.DisplayWayland, want: "mask requires"},
		"until mask":       {step: "click: [1, 1]\n        record: {name: r, until: {pixels: unchanged, masks: [['${top} - 1', 0, 1, 1]]}}", display: gui.DisplayWayland, want: "vars.kago.yaml:11: s: masks:"},
		"scenario masks":   {step: "key: x\n    settling: {masks: [['${top} - 1', 0, 1, 1]]}", display: gui.DisplayWayland, want: "vars.kago.yaml:11: s: masks:"},
		"active ok":        {step: "click: ['${far}', 1]\n        window: active", display: gui.DisplayX11},
		"x11 ok":           {step: "click: [10, '${top} + ${gap}']", display: gui.DisplayX11},
		"wayland ok":       {step: "click: [10, '${top} + ${gap}']", display: gui.DisplayWayland},
		"display unneeded": {step: "click: [10, '${gap}']", display: gui.DisplayWindows},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeSpec(t, strings.Replace(evalSpec, "STEP", test.step, 1), nil)
			_, _, err := LoadLines(path, test.display)
			if test.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want %q", err, test.want)
			}
			if !strings.Contains(test.want, "invalid coordinate") {
				if _, err := Load(path); err != nil {
					t.Fatal("a display-dependent error failed loading without a display:", err)
				}
			}
		})
	}
	path := writeSpec(t, "version: '1'\nvars: {top: {wayland: 0}}\nsettling: {masks: [[0, '${top} - 1', 1, 1]]}\napp: {command: app, size: [320, 240]}\nscenarios: [{name: s, steps: [{key: x}]}]\n", nil)
	if _, _, err := LoadLines(path, gui.DisplayWayland); err == nil || !strings.Contains(err.Error(), ":3: masks: ") {
		t.Fatalf("suite masks: %v", err)
	}
}

// TestCoordinateEvaluateValues gives each display its own value, in every
// coordinate key, and leaves integers as written.
func TestCoordinateEvaluateValues(t *testing.T) {
	source := strings.Replace(evalSpec, "      - STEP\n", `      - click: [1, '${top} + ${gap}']
      - drag: ['${gap}', 1, '${top} + 1', 2]
      - wheel: [1, '${top}', '0 - ${gap}']
      - shot: {name: a, masks: [['${gap}', '${top} + 1', 3, 4]]}
`, 1)
	path := writeSpec(t, source, nil)
	for display, want := range map[gui.Display][4][]int{
		gui.DisplayX11:     {{1, 48}, {12, 1, 37, 2}, {1, 36, -12}, {12, 37, 3, 4}},
		gui.DisplayWayland: {{1, 12}, {12, 1, 1, 2}, {1, 0, -12}, {12, 1, 3, 4}},
	} {
		spec, _, err := LoadLines(path, display)
		if err != nil {
			t.Fatal(err)
		}
		steps := spec.Scenarios[0].Steps
		got := [4][]int{steps[0].Input().Points, steps[1].Input().Points, steps[2].Input().Points, steps[3].Shot.Masks.Ints()[0]}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %v, want %v", display, got, want)
		}
	}
}

func TestCoordinateJSON(t *testing.T) {
	step := Step{Click: []Coordinate{{Value: 3}, {Value: 48, Expression: "${top} + 12", evaluated: true}}}
	data, err := json.Marshal(step)
	if err != nil || string(data) != `{"click":[3,"${top} + 12"]}` {
		t.Fatalf("%s %v", data, err)
	}
	var back Step
	if err := json.Unmarshal(data, &back); err != nil || back.Click[0].Value != 3 || back.Click[1].Expression != "${top} + 12" {
		t.Fatalf("%+v %v", back, err)
	}
	if err := json.Unmarshal([]byte(`{"click":[1,"1 *"]}`), &back); err == nil {
		t.Fatal("invalid expression decoded")
	}
}
