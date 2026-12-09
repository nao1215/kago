package spec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/driver"
)

// varsSpec is a spec whose vars section is replaced by the test.
const varsSpec = "version: '1'\nVARS\napp: {command: app, size: [320, 240]}\nscenarios:\n  - name: s\n    steps:\n      - click: [10, '${top} + 12']\n"

// writeSpec writes a spec, and optional files beside it, into a new directory.
func writeSpec(t *testing.T, source string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "vars.kago.yaml")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestVarsLoad(t *testing.T) {
	path := writeSpec(t, strings.Replace(varsSpec, "VARS", "vars: {gap: 12}\nvars_from: shared.yaml", 1), map[string]string{"shared.yaml": "# shared\ntop: {x11: 36, wayland: 0, windows: 4}\n"})
	spec, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	top, ok := spec.lookupVar("top")
	if !ok || top.named()[2] != "windows" {
		t.Fatalf("top %+v", top)
	}
	if gap, ok := spec.lookupVar("gap"); !ok || gap.displays != nil || gap.value != 12 {
		t.Fatalf("gap %+v", gap)
	}
	if c := spec.Scenarios[0].Steps[0].Click[1]; c.known() || c.Expression != "${top} + 12" {
		t.Fatalf("loading evaluated the expression: %+v", c)
	}
	for display, want := range map[driver.Display]int{driver.DisplayX11: 48, driver.DisplayWayland: 12, driver.DisplayWindows: 16} {
		spec, _, err := LoadLines(path, display)
		if err != nil {
			t.Fatal(display, err)
		}
		if got := spec.Scenarios[0].Steps[0].Input().Points; got[0] != 10 || got[1] != want {
			t.Fatalf("%s: %v, want [10 %d]", display, got, want)
		}
	}
}

func TestVarsErrors(t *testing.T) {
	for name, test := range map[string]struct {
		vars  string
		files map[string]string
		want  string
	}{
		"unknown display":      {vars: "vars: {top: {x11: 1, android: 2}}", want: `vars.kago.yaml:2: unknown display "android" (want x11, wayland, windows, macos)`},
		"duplicate display":    {vars: "vars: {top: {x11: 1, x11: 2}}", want: `mapping key "x11" already defined`},
		"duplicate name":       {vars: "vars: {top: 1, top: 2}", want: `mapping key "top" already defined`},
		"no display":           {vars: "vars: {top: {}}", want: "names no display"},
		"text value":           {vars: "vars: {top: x}", want: "expected an integer or a mapping of displays"},
		"float value":          {vars: "vars: {top: {x11: 1.5}}", want: "expected int"},
		"too large":            {vars: "vars: {top: 2147483648}", want: "2147483648 exceeds 2147483647"},
		"builtin name":         {vars: "vars: {scenario: 1}", want: "var scenario is a built-in variable"},
		"invalid name":         {vars: "vars: {a-b: 1}", want: `invalid var name "a-b"`},
		"undefined":            {vars: "vars: {gap: 1, bottom: 2}", want: "vars.kago.yaml:7: s: click: \"${top} + 12\" references ${top}, which no var defines (defined: bottom, gap)"},
		"none defined":         {vars: "", want: "which no var defines (no vars are defined)"},
		"in both":              {vars: "vars: {top: 1}\nvars_from: shared.yaml", files: map[string]string{"shared.yaml": "top: 2\n"}, want: "vars.kago.yaml:3: var top is defined both in vars and in vars_from"},
		"missing file":         {vars: "vars_from: missing.yaml", want: "vars.kago.yaml:2: vars_from missing.yaml: no such file or directory"},
		"directory":            {vars: "vars_from: sub", files: map[string]string{}, want: "vars_from sub: is not a regular file"},
		"file display":         {vars: "vars_from: shared.yaml", files: map[string]string{"shared.yaml": "top: 1\ngap: {x11: 1, mac: 2}\n"}, want: `vars.kago.yaml:2: vars_from shared.yaml:2: unknown display "mac"`},
		"file not a mapping":   {vars: "vars_from: shared.yaml", files: map[string]string{"shared.yaml": "- top\n"}, want: "vars_from shared.yaml:1: expected string mapping"},
		"file version key":     {vars: "vars_from: shared.yaml", files: map[string]string{"shared.yaml": "version: '1'\ntop: 1\n"}, want: "vars_from shared.yaml:1: expected an integer or a mapping of displays"},
		"file empty":           {vars: "vars_from: shared.yaml", files: map[string]string{"shared.yaml": ""}, want: "vars_from shared.yaml:1: expected one mapping"},
		"file syntax":          {vars: "vars_from: shared.yaml", files: map[string]string{"shared.yaml": "top: [1\n"}, want: "vars_from shared.yaml:"},
		"expression syntax":    {vars: "vars: {top: 1}", want: "invalid coordinate"},
		"expression in a text": {vars: "vars: {top: 1}", want: "type references ${top}, a var: vars are integers for the coordinates"},
	} {
		t.Run(name, func(t *testing.T) {
			source := strings.Replace(varsSpec, "VARS", test.vars, 1)
			switch name {
			case "expression syntax":
				source = strings.Replace(source, "'${top} + 12'", "'${top} * 2'", 1)
			case "expression in a text":
				source = strings.Replace(source, "- click: [10, '${top} + 12']", "- type: 'at ${top}'", 1)
			}
			path := writeSpec(t, source, test.files)
			if name == "directory" {
				if err := os.Mkdir(filepath.Join(filepath.Dir(path), "sub"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want %q", err, test.want)
			}
		})
	}
}

// TestVarsFormat writes vars, vars_from and expressions back as written, in
// both fmt and fmt --resolved, and reaches a fixed point.
func TestVarsFormat(t *testing.T) {
	source := strings.Replace(varsSpec, "VARS", "vars: {top: {windows: 0, x11: 36}, gap: 12}\nvars_from: shared.yaml", 1)
	source = strings.Replace(source, "- click: [10, '${top} + 12']", "- click: [10, '${top} + 12']\n      - shot: {name: a, masks: [[0, '${top}', '320 - ${gap}', 30]]}\nsettling: {masks: [['${tab}', 0, 1, 1]]}", 1)
	path := writeSpec(t, source, map[string]string{"shared.yaml": "tab: {wayland: 3}\n"})
	spec, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, format := range map[string]func(*Spec) ([]byte, error){"fmt": Format, "fmt --resolved": FormatResolved} {
		data, err := format(spec)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"vars:\n  gap: 12\n  top:\n    x11: 36\n    windows: 0\nvars_from: shared.yaml\n", "click: [10, \"${top} + 12\"]", "- [0, \"${top}\", \"320 - ${gap}\", 30]", "- [\"${tab}\", 0, 1, 1]"} {
			if !strings.Contains(string(data), want) {
				t.Fatalf("%s lacks %q:\n%s", name, want, data)
			}
		}
		again, err := Parse(path, data)
		if err != nil {
			t.Fatal(name, err)
		}
		fixed, err := format(again)
		if err != nil || string(fixed) != string(data) {
			t.Fatalf("%s is not a fixed point: %v\n%s\n%s", name, err, data, fixed)
		}
	}
}
