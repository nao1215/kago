package hygiene

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/goccy/go-yaml"
	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/spec"
)

func checkDiagnostics(path string, f *ast.File, add func(string, string)) {
	if !strings.HasPrefix(path, "internal/cli/") || strings.HasSuffix(path, "_test.go") {
		return
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name == "emit" {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if selector.Sel.Name != "Fprintf" && selector.Sel.Name != "Fprintln" && selector.Sel.Name != "WriteString" {
				return true
			}
			if len(call.Args) > 0 {
				if writer, ok := call.Args[0].(*ast.Ident); ok && writer.Name == "stderr" {
					add("K008", "route errors through the coded emit boundary")
				}
			}
			return true
		})
	}
}

// ErrorFixtures is the repository directory of specs that each fail loading
// with one error, and of errors.golden, the first line each one prints.
const ErrorFixtures = "internal/dev/hygiene/testdata/errors"

// verb matches one fmt verb of a format string.
var verb = regexp.MustCompile(`%[-+# 0-9.]*[a-zA-Z]`)

// CheckErrorGolden loads every error fixture and compares its first line with
// errors.golden, and requires every message format of a validate or check
// function in the spec sources to occur in some golden line, so each spec
// error is shown with its code and source line.
func CheckErrorGolden(dir string, specDir fs.FS) []string {
	// #nosec G304 -- The golden file is inside the repository being checked.
	data, err := os.ReadFile(filepath.Join(dir, "errors.golden"))
	if err != nil {
		return []string{err.Error()}
	}
	golden := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		name, message, _ := strings.Cut(line, " ")
		golden[name] = message
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.kago.yaml"))
	if err != nil {
		return []string{err.Error()}
	}
	var issues []string
	for _, path := range paths {
		name := filepath.Base(path)
		_, err := spec.Load(path)
		if err == nil {
			issues = append(issues, name+" loads without an error")
			continue
		}
		got, _, _ := strings.Cut(strings.ReplaceAll(err.Error(), dir+string(filepath.Separator), ""), "\n")
		if golden[name] != got {
			issues = append(issues, fmt.Sprintf("%s prints %q; errors.golden has %q", name, got, golden[name]))
		}
		delete(golden, name)
	}
	for name := range golden {
		issues = append(issues, "errors.golden lists "+name+", which does not exist")
	}
	messages := strings.Split(string(data), "\n")
	for _, format := range specFormats(specDir) {
		pattern := regexp.MustCompile(verb.ReplaceAllString(regexp.QuoteMeta(format), ".*"))
		found := false
		for _, m := range messages {
			found = found || pattern.MatchString(m)
		}
		if !found {
			issues = append(issues, fmt.Sprintf("no error fixture shows %q", format))
		}
	}
	sort.Strings(issues)
	return issues
}

// specFormats collects the message formats of fmt.Errorf in the validate and
// check functions of the spec package; a format of verbs alone is skipped.
func specFormats(specDir fs.FS) []string {
	names, err := fs.Glob(specDir, "*.go")
	if err != nil {
		return []string{err.Error()}
	}
	var formats []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := fs.ReadFile(specDir, name)
		if err != nil {
			return []string{err.Error()}
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, data, 0)
		if err != nil {
			return []string{err.Error()}
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !strings.HasPrefix(fn.Name.Name, "validate") && !strings.HasPrefix(fn.Name.Name, "check") {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Errorf" {
					return true
				}
				lit, ok := call.Args[0].(*ast.BasicLit)
				format, _ := strconv.Unquote(litValue(lit, ok))
				if strings.ContainsFunc(verb.ReplaceAllString(format, ""), unicode.IsLetter) {
					formats = append(formats, format)
				}
				return true
			})
		}
	}
	return formats
}

var codePattern = regexp.MustCompile(`\bKGO[2-5][0-9]{3}\b`)

// CheckDiagnostic rejects a user error without a registered matching exit code.
func CheckDiagnostic(exit int, output string) error {
	if exit < 2 {
		return nil
	}
	for _, name := range codePattern.FindAllString(output, -1) {
		if entry, ok := diag.Lookup(name); ok && entry.Code.ExitCode() == exit {
			return nil
		}
	}
	return fmt.Errorf("exit %d has no registered diagnostic", exit)
}

// CheckSpecDiagnostics requires an atago exit-two assertion and source snapshot for every spec code.
func CheckSpecDiagnostics(data []byte, snapshots fs.FS) error {
	var suite struct {
		Scenarios []struct {
			Steps []struct {
				Assert struct {
					Exit   int `yaml:"exit_code"`
					Stderr struct {
						Snapshot string `yaml:"snapshot"`
					} `yaml:"stderr"`
				} `yaml:"assert"`
			} `yaml:"steps"`
		} `yaml:"scenarios"`
	}
	if err := yaml.Unmarshal(data, &suite); err != nil {
		return err
	}
	seen := map[string]bool{}
	location := regexp.MustCompile(`^KGO2[0-9]{3}: [^\n]+:[1-9][0-9]*:`)
	for _, scenario := range suite.Scenarios {
		for _, step := range scenario.Steps {
			if step.Assert.Exit != 2 {
				continue
			}
			data, err := fs.ReadFile(snapshots, step.Assert.Stderr.Snapshot)
			if err != nil {
				return err
			}
			if !location.Match(data) || CheckDiagnostic(2, string(data)) != nil {
				return fmt.Errorf("spec diagnostic snapshot lacks a registered code and source line")
			}
			seen[codePattern.FindString(string(data))] = true
		}
	}
	for _, entry := range diag.All() {
		if entry.Code.ExitCode() == 2 && !seen[entry.Code.String()] {
			return fmt.Errorf("missing atago spec contract for %s", entry.Code)
		}
	}
	return nil
}

// DiagnosticsPath is the generated diagnostic catalogue the documentation site renders.
const DiagnosticsPath = "schema/diagnostics.json"

// catalogEntry is one diagnostic as the catalogue publishes it.
type catalogEntry struct {
	// Code is the searchable identifier, such as KGO2001.
	Code string `json:"code"`
	// ExitCode is the process exit status the diagnostic produces.
	ExitCode int `json:"exit_code"`
	// Summary states the problem in one line.
	Summary string `json:"summary"`
	// Detail explains the failed contract.
	Detail string `json:"detail"`
	// Fix gives a concrete next action.
	Fix string `json:"fix"`
}

// DiagnosticCatalog renders every registered diagnostic in numeric order as indented JSON.
func DiagnosticCatalog() ([]byte, error) {
	entries := []catalogEntry{}
	for _, e := range diag.All() {
		entries = append(entries, catalogEntry{Code: e.Code.String(), ExitCode: e.Code.ExitCode(), Summary: e.Summary, Detail: e.Detail, Fix: e.Fix})
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// CheckDiagnosticCatalog compares the committed catalogue with the registry.
func CheckDiagnosticCatalog(want, got []byte) error {
	if !bytes.Equal(want, got) {
		return fmt.Errorf("%s drifted from the diagnostic registry; run go tool kagodev generate and review the diff", DiagnosticsPath)
	}
	return nil
}

// checkDiagnosticFile compares the committed catalogue under root with the registry.
func checkDiagnosticFile(root string) error {
	want, err := DiagnosticCatalog()
	if err != nil {
		return err
	}
	// #nosec G304 -- The generated catalogue is inside the repository being checked.
	got, err := os.ReadFile(filepath.Join(root, DiagnosticsPath))
	if err != nil {
		return err
	}
	return CheckDiagnosticCatalog(want, got)
}
