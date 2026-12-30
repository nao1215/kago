package hygiene

import (
	"fmt"
	"io/fs"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/spec"

	"github.com/goccy/go-yaml"
	"github.com/mattn/go-shellwords"
)

type coverageCell struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}
type coverageMatrix struct {
	Version  int                                `json:"version"`
	Toolkits []string                           `json:"toolkits"`
	Features map[string]map[string]coverageCell `json:"features"`
}

var coverageRows = []string{"ascii", "japanese", "accented", "shortcut", "click", "double-click", "context-menu", "drag", "wheel", "menu", "dialog", "second-window", "animation", "delayed-redraw", "blinking-cursor", "splash", "child-process"}

// CheckThirdparty requires concrete spec steps and checkpoints for matrix cells.
func CheckThirdparty(root fs.FS) []string {
	data, err := fs.ReadFile(root, "matrix.yaml")
	if err != nil {
		return []string{err.Error()}
	}
	var matrix coverageMatrix
	if err := yaml.UnmarshalWithOptions(data, &matrix, yaml.Strict()); err != nil {
		return []string{err.Error()}
	}
	found := map[string]map[string]bool{}
	paths, err := fs.Glob(root, "*.kago.yaml")
	if err != nil {
		return []string{err.Error()}
	}
	var issues []string
	for _, path := range paths {
		source, err := fs.ReadFile(root, path)
		if err != nil {
			issues = append(issues, err.Error())
			continue
		}
		toolkit := headerValue(source, "Toolkit")
		suite, err := spec.Parse(path, source)
		if err != nil {
			issues = append(issues, err.Error())
			continue
		}
		if found[toolkit] == nil {
			found[toolkit] = map[string]bool{}
		}
		issues = append(issues, checkThirdpartySpec(path, source, suite)...)
		for _, scenario := range suite.Scenarios {
			// The app and settling kago runs: a scenario's app merges over the suite's.
			resolved := suite.Resolve(scenario)
			collectCoverage(scenario.Steps, resolved.App, resolved.Settling.AfterInput, found[toolkit])
		}
	}
	return append(issues, checkCoverageCells(matrix, found)...)
}
func headerValue(source []byte, name string) string {
	for _, line := range strings.Split(string(source), "\n") {
		if value, ok := strings.CutPrefix(line, "# "+name+": "); ok {
			return value
		}
	}
	return ""
}
func checkThirdpartySpec(path string, source []byte, suite *spec.Spec) []string {
	var issues []string
	for _, field := range []string{"Toolkit", "Install", "Approved-with", "Covers"} {
		if headerValue(source, field) == "" {
			issues = append(issues, path+": missing "+field+" header")
		}
	}
	if !strings.Contains(string(source), "nothing is reported upstream") {
		issues = append(issues, path+": missing failure ownership")
	}
	apps := []spec.App{suite.App}
	for _, scenario := range suite.Scenarios {
		if scenario.App != nil {
			apps = append(apps, suite.Resolve(scenario).App)
			issues = append(issues, repeatedAppKeys(path, scenario.Name, suite.App, *scenario.App)...)
		}
	}
	for _, app := range apps {
		for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME"} {
			if !strings.HasPrefix(app.Env[key], "${workdir}/") {
				issues = append(issues, path+": unisolated "+key)
			}
		}
		if app.Env["LANG"] != "C.UTF-8" || app.Env["GTK_THEME"] == "" || app.Env["QT_STYLE_OVERRIDE"] == "" {
			issues = append(issues, path+": missing locale or theme")
		}
	}
	if strings.Contains(string(source), "masks:") && !strings.Contains(string(source), "# Mask justification:") {
		issues = append(issues, path+": unexplained mask")
	}
	return issues
}

// repeatedAppKeys names what a scenario's app writes again with the suite's
// value. kago merges a scenario's env over the suite's and keeps every key the
// scenario leaves out, so a copy only drifts from the suite unnoticed.
func repeatedAppKeys(path, scenario string, suite, app spec.App) []string {
	var issues []string
	for key, value := range app.Env {
		if suiteValue, ok := suite.Env[key]; ok && suiteValue == value {
			issues = append(issues, path+": "+scenario+" app repeats the suite's env "+key)
		}
	}
	suiteValue, value := reflect.ValueOf(suite), reflect.ValueOf(app)
	for i := range value.NumField() {
		name := value.Type().Field(i).Name
		field := value.Field(i)
		if name == "Command" || name == "Env" || field.IsZero() {
			continue
		}
		if reflect.DeepEqual(field.Interface(), suiteValue.Field(i).Interface()) {
			issues = append(issues, path+": "+scenario+" app repeats the suite's "+name)
		}
	}
	slices.Sort(issues)
	return issues
}

func checkCoverageCells(matrix coverageMatrix, found map[string]map[string]bool) []string {
	var issues []string
	if matrix.Version != 1 {
		issues = append(issues, "unsupported matrix version")
	}
	columns := map[string]bool{}
	for _, toolkit := range matrix.Toolkits {
		if columns[toolkit] {
			issues = append(issues, "duplicate toolkit "+toolkit)
		}
		columns[toolkit] = true
	}
	for _, toolkit := range []string{"GTK4", "GTK3", "Qt6", "Tk"} {
		if !columns[toolkit] {
			issues = append(issues, "missing toolkit "+toolkit)
		}
	}
	for toolkit := range found {
		if !columns[toolkit] {
			issues = append(issues, "undeclared toolkit "+toolkit)
		}
	}
	for _, row := range coverageRows {
		if _, ok := matrix.Features[row]; !ok {
			issues = append(issues, "missing matrix row "+row)
		}
	}
	for row, cells := range matrix.Features {
		for _, toolkit := range matrix.Toolkits {
			issues = append(issues, checkCoverageCell(row, toolkit, cells[toolkit], found[toolkit][row])...)
		}
	}
	for row := range matrix.Features {
		if len(matrix.Features[row]) != len(columns) {
			issues = append(issues, fmt.Sprintf("%s: column count differs", row))
		}
	}
	return issues
}
func checkCoverageCell(row, toolkit string, cell coverageCell, present bool) []string {
	var issues []string
	required := toolkit == "GTK4" || toolkit == "GTK3" || toolkit == "Qt6" || toolkit == "Tk"
	if required && cell.Status != "required" {
		issues = append(issues, row+"/"+toolkit+": required cell cannot be waived")
	}
	switch cell.Status {
	case "required":
		if !present {
			issues = append(issues, row+"/"+toolkit+": no input/checkpoint coverage")
		}
	case "not applicable":
		if len(strings.TrimSpace(cell.Reason)) < 24 {
			issues = append(issues, row+"/"+toolkit+": missing applicability reason")
		}
	default:
		issues = append(issues, row+"/"+toolkit+": missing or invalid cell")
	}
	return issues
}

// collectCoverage records the matrix rows the steps cover. An animation or a
// delayed redraw is covered only by a shot after a condition wait: an explicit
// wait other than delay, or the automatic settling after an input, which
// settles says applies unless the step turns it off.
func collectCoverage(steps []spec.Step, app spec.App, settles bool, found map[string]bool) {
	pending := map[string]bool{}
	action, waited := false, false
	dialog := false
	for step := range spec.EachStep(steps) {
		switch {
		case step.Repeat != nil || step.Burst != nil:
			// Their steps follow; a burst settles after its last input, as each input does.
		case step.Wait != nil:
			waited = step.Wait.Delay.IsZero()
		case step.Shot == nil:
			inputCoverage(*step, pending)
			action = true
			if step.AfterInput != nil {
				waited = *step.AfterInput
			} else {
				waited = settles
			}
		default:
			for row := range pending {
				found[row] = true
			}
			name := strings.TrimPrefix(step.Shot.Name, "feature-")
			dialog = checkpointCoverage(name, *step, app, action, waited, dialog, found)
			pending = map[string]bool{}
			action, waited = false, false
		}
	}
}
func checkpointCoverage(name string, step spec.Step, app spec.App, action, waited, dialog bool, found map[string]bool) bool {
	switch name {
	case "menu", "second-window":
		if action {
			found[name] = true
		}
	case "dialog-open":
		dialog = action
	case "dialog-closed":
		if dialog && action {
			found["dialog"] = true
		}
	case "animation", "delayed-redraw":
		if action && waited {
			found[name] = true
		}
	case "blinking-cursor":
		if action && caretMask(step.Shot.Masks.Ints()) {
			found[name] = true
		}
	case "splash", "child-process":
		flag := "--splash"
		if name == "child-process" {
			flag = "--child"
		}
		args, err := shellwords.Parse(app.Cmd())
		if err == nil && len(args) > 0 && slices.Contains(args[1:], flag) {
			found[name] = true
		}
	}
	return dialog
}

func caretMask(masks [][]int) bool {
	return len(masks) == 1 && len(masks[0]) == 4 && masks[0][2] <= 4 && masks[0][3] <= 40
}
func inputCoverage(step spec.Step, found map[string]bool) {
	if step.Type != nil {
		for _, r := range *step.Type {
			if r >= 'A' && r <= 'z' {
				found["ascii"] = true
			}
			if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
				found["japanese"] = true
			}
			if r > 127 && unicode.In(r, unicode.Latin) {
				found["accented"] = true
			}
		}
	}
	if step.Key != nil {
		if keys, err := gui.ParseChord(*step.Key, runtime.GOOS); err == nil && len(keys) > 1 {
			found["shortcut"] = true
		}
	}
	if step.Click != nil {
		found["click"] = true
		if step.Times == 2 {
			found["double-click"] = true
		}
		if step.Button == gui.Right {
			found["context-menu"] = true
		}
	}
	if step.Drag != nil {
		found["drag"] = true
	}
	if step.Wheel != nil {
		found["wheel"] = true
	}
}
