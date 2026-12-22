package spec

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
	"pgregory.net/rapid"
)

const minimalSpec = `version: "1"
app: {command: app, size: [320, 240]}
scenarios:
  - name: test
    steps:
      - shot: initial
`

func TestStrictSpec(t *testing.T) {
	if _, err := Parse("valid.kago.yaml", []byte(minimalSpec)); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]string{
		"unknown":             strings.Replace(minimalSpec, "command:", "comand:", 1),
		"wrong command type":  strings.Replace(minimalSpec, "command: app", "command: [app]", 1),
		"numeric command":     strings.Replace(minimalSpec, "command: app", "command: 42", 1),
		"oversized frame":     strings.Replace(minimalSpec, "320, 240", "8192, 8192", 1),
		"wrong dimension":     strings.Replace(minimalSpec, "320, 240", "320, false", 1),
		"unknown nested shot": strings.Replace(minimalSpec, "shot: initial", "shot: {name: initial, surprise: true}", 1),
		"multiple actions":    strings.Replace(minimalSpec, "shot: initial", "shot: initial\n        key: x", 1),
		"invalid wait":        strings.Replace(minimalSpec, "shot: initial", "wait: -1s", 1),
		"invalid coordinate":  strings.Replace(minimalSpec, "shot: initial", "click: [320, 0]", 1),
		"invalid mask":        strings.Replace(minimalSpec, "shot: initial", "shot: {name: initial, masks: [[0, 0, -1, 2]]}", 1),
		"unsafe name":         strings.Replace(minimalSpec, "shot: initial", "shot: ../escape", 1),
		"invalid threshold":   strings.Replace(minimalSpec, "shot: initial", "shot: {name: initial, threshold: {percent: .nan}}", 1),
		"duplicate key":       strings.Replace(minimalSpec, "command: app", "command: app, command: bad", 1),
		"second document":     minimalSpec + "---\nunknown: key\n",
		"mods on a key":       strings.Replace(minimalSpec, "shot: initial", "key: a\n        mods: [ctrl]", 1),
		"mods on text":        strings.Replace(minimalSpec, "shot: initial", "type: a\n        mods: [shift]", 1),
		"unknown modifier":    strings.Replace(minimalSpec, "shot: initial", "click: [1, 1]\n        mods: [banana]", 1),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse("bad.kago.yaml", []byte(source))
			if err == nil {
				t.Fatal("invalid spec accepted")
			}
			if !strings.Contains(err.Error(), "bad.kago.yaml:") {
				t.Fatal("missing source location", err)
			}
		})
	}
}

func TestCmdOrCtrlInput(t *testing.T) {
	want := driver.Ctrl
	if thisHost.goos == "darwin" {
		want = driver.Super
	}
	for _, action := range []string{"click: [1, 1]", "move: [1, 1]", "drag: [1, 1, 2, 2]", "wheel: [1, 1, -1]"} {
		source := strings.Replace(minimalSpec, "shot: initial", "{"+action+", mods: [cmdorctrl, shift]}", 1)
		suite, err := Parse("mods.kago.yaml", []byte(source))
		if err != nil {
			t.Error(err)
			continue
		}
		step := suite.Scenarios[0].Steps[0]
		if got := step.Input().Modifiers; !slices.Equal(got, []driver.Modifier{want, driver.Shift}) {
			t.Errorf("%s modifiers = %v, want [%s shift]", action, got, want)
		}
		if step.Mods[0] != "cmdorctrl" {
			t.Errorf("%s changed the written modifier to %q", action, step.Mods[0])
		}
	}
	for _, action := range []string{"key: cmdorctrl-" + string(want) + "-a", "{click: [0, 0], mods: [" + string(want) + ", cmdorctrl]}"} {
		source := strings.Replace(minimalSpec, "shot: initial", action, 1)
		if _, err := Parse("duplicate.kago.yaml", []byte(source)); err == nil || !strings.Contains(err.Error(), "duplicate modifier") {
			t.Errorf("%s error = %v, want duplicate modifier", action, err)
		}
	}
}

func TestSpecProperties(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		name := rapid.StringMatching(`[a-z][a-z0-9]{0,20}`).Draw(t, "name")
		source := strings.Replace(minimalSpec, "shot: initial", "shot: "+name, 1)
		spec, err := Parse("generated.kago.yaml", []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		if spec.Scenarios[0].Steps[0].Shot.Name != name {
			t.Fatal("shot changed")
		}
	})
}
func FuzzParse(f *testing.F) {
	f.Add([]byte(minimalSpec))
	f.Add([]byte("version: [1]"))
	f.Fuzz(func(t *testing.T, data []byte) {
		spec, err := Parse("fuzz.kago.yaml", data)
		if err == nil && (spec == nil || len(spec.Scenarios) == 0) {
			t.Fatal("empty spec accepted")
		}
	})
}

func TestWaitChoiceLocation(t *testing.T) {
	source := strings.Replace(minimalSpec, "shot: initial", "wait: {delay: 1s, stable_for: 1s}", 1)
	_, err := Parse("choice.kago.yaml", []byte(source))
	if err == nil || !strings.Contains(err.Error(), "choice.kago.yaml:6:") {
		t.Fatalf("missing wait source line: %v", err)
	}
}

func TestLoadLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.kago.yaml")
	source := minimalSpec + "  - {name: flow, steps: [{shot: second}]}\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	spec, lines, err := LoadLines(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Scenarios) != 2 || !slices.Equal(lines, []int{4, 7}) {
		t.Fatalf("lines %v", lines)
	}
	if _, _, err := LoadLines(filepath.Join(t.TempDir(), "missing.kago.yaml"), ""); err == nil {
		t.Fatal("missing file accepted")
	}
}

// TestLoadRejectsFIFOSpec proves a spec file that is a FIFO with no writer,
// as a directory walk can find, fails loading instead of blocking it.
func TestLoadRejectsFIFOSpec(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.kago.yaml")
	if out, err := process.Run(context.Background(), "", os.Environ(), "mkfifo", path); err != nil {
		t.Fatalf("mkfifo: %v: %s", err, out)
	}
	done := make(chan error, 1)
	go func() { _, err := Load(path); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("FIFO spec: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load blocked on a FIFO spec")
	}
}

// TestLoadRejectsFIFOFixture proves a fixture source that is a FIFO with no
// writer fails loading instead of blocking it.
func TestLoadRejectsFIFOFixture(t *testing.T) {
	dir := t.TempDir()
	if out, err := process.Run(context.Background(), "", os.Environ(), "mkfifo", filepath.Join(dir, "pipe")); err != nil {
		t.Fatalf("mkfifo: %v: %s", err, out)
	}
	path := filepath.Join(dir, "a.kago.yaml")
	source := strings.Replace(minimalSpec, "command: app", "command: app, fixtures: [{path: copy, from: pipe}]", 1)
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := Load(path); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("FIFO fixture source: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load blocked on a FIFO fixture source")
	}
}

// TestByteOrderMark reads a spec and a vars file that start with a UTF-8 byte
// order mark, as Windows PowerShell 5 writes them.
func TestByteOrderMark(t *testing.T) {
	const mark = "\ufeff"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vars.yaml"), []byte(mark+"left: 3\n"), 0600); err != nil {
		t.Fatal(err)
	}
	source := mark + "scenarios: [{name: one, steps: [{click: ['${left}', 1]}]}]\nversion: '1'\nvars_from: vars.yaml\napp: {command: app, size: [8, 8]}\n"
	path := filepath.Join(dir, "bom.kago.yaml")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
	if names := ScenarioNames([]byte(source)); len(names) != 1 || names[0].Name != "one" {
		t.Fatal(names)
	}
}
