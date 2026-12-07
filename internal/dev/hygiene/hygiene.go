// Package hygiene enforces repository decisions with fixture-testable checks.
package hygiene

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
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

	"github.com/nao1215/kago/internal/spec"

	"github.com/nao1215/kago/internal/diag"
)

// Decision records the reason and repair for one repository rule.
type Decision struct{ ID, Name, Reason, Fix, Tests string }

// Decisions lists the enforced rules and their fixture tests.
var Decisions = []Decision{
	{"K027", "key-references", "Diagnostics, meanings and engine messages that name a key as scope.key must name a key that exists, so a rename cannot leave users searching for a key", "Write the current scope and key, or drop the reference", "TestKeyReferences/TestKeyReferencesGuard"},
	{"K026", "retired-vocabulary", "kago is unreleased, so words it no longer spells must not survive in identifiers, messages or documents, and no table may map old keys to new ones", "Use the current key; delete the old word, the alias or the migration table", "TestRetiredVocabulary/TestRetiredVocabularyGuard"},
	{"K030", "expansion-table", "Word.Expands is the one list of fields whose ${name} references expand, so parsing checks exactly the fields running expands", "Expand through execution.expandField with the key as a literal, and set Expands on that word", "TestExpansionTable/TestExpansionTableGuard"},
	{"K029", "checked-kinds", "Every value reaching a driver was checked while parsing, so a typo fails at load time and not inside a driver", "Give the kind a check in the kind table, or list it in uncheckedKinds with the reason free text is enough", "TestCheckedKinds/TestCheckedKindsGuard"},
	{"K028", "wait-condition", "Which condition a wait selects is decided in one place, so execution and measurement cannot disagree", "Branch on Wait.condition() instead of the Wait fields delay, stable_for, screen and file", "TestWaitCondition/TestWaitConditionGuard"},
	{"K025", "platform-wiring", "Only Linux builds import the Linux driver, so kago still builds for other systems", "Import internal/driver/linux from a _linux.go file or a file whose build constraint requires linux", "TestPlatformWiring/TestPlatformWiringGuard"},
	{"K024", "size-limits", "The client and frame size limits are named once in the driver contract", "Use driver.MaxSide, driver.MaxPixels or driver.CheckSize", "TestSizeLimits/TestSizeLimitsGuard"},
	{"K023", "atago-alignment", "A key kago shares with atago keeps atago's kind and meaning unless an exception says why, a key atago lacks records why a GUI test needs it, meanings do not name atago, and schema/atago-alignment.txt shows both meanings for review", "Rename the key to atago's word, or record the counterpart, exception or kago-only reason in atago.go, then run go tool kagodev generate", "TestAtagoAlignment/TestAtagoAlignmentGuard/TestAtagoKeysGuard/TestAtagoSnapshot"},
	{"K022", "decision-tests", "Every decision names test functions that exist", "Correct the Tests list of the decision", "TestDecisionTests/TestDecisionTestsGuard"},
	{"K021", "report-keys", "Serialized steps use the spec's own keys, and Go names follow the keys they bind", "Make the JSON tag of a bound field equal its vocabulary key, and name the field and its object kind after the key in CamelCase", "TestReportKeys/TestReportKeysGuard"},
	{"K020", "value-rules", "A single field's value rule lives in its kind, so every scope applies it", "Move the range or enum check into the kind table", "TestValueRules/TestValueRulesGuard"},
	{"K019", "explain-hint", "The explain hint is appended by the diagnostic itself, so it cannot drift from the code", "Remove the hand-written hint; diag appends it", "TestExplainHint/TestExplainHintGuard"},
	{"K018", "atomic-output", "Engine outputs are replaced atomically and privately in one place", "Write through writeFile or writeBytes", "TestAtomicOutput/TestAtomicOutputGuard"},
	{"K017", "engine-defaults", "Spec defaults are named once and bound to vocabulary keys, so the schema and the runtime cannot disagree", "Add a constant to the spec defaults block and use it", "TestEngineDefaults/TestEngineDefaultsGuard"},
	{"K016", "binding-equivalence", "A key bound in several scopes accepts and means the same values in each, and a path kind accepts while parsing exactly what its resolver accepts while running", "Split the key or move its value rule into its kind; resolve paths with execution.resolvePath, never by joining the workdir", "TestBindingEquivalence/TestBindingEquivalenceGuard/TestResolveGuard"},
	{"K015", "thirdparty-matrix", "Required toolkit features need input and checkpoint evidence", "Add a concrete spec probe for every missing matrix cell", "TestThirdpartyMatrix/TestThirdpartyMatrixGuard"},
	{"K014", "measure-names", "Metric labels are local to a scenario", "Remove the scenario prefix from measure labels", "TestVocabularyMeasureNames/TestVocabularyMeasureNamesGuard"},
	{"K013", "format-round-trip", "Canonical formatting preserves the spec and reaches a fixed point", "Preserve every value and emit deterministic YAML", "TestFormatProperties/TestFormatPropertiesGuard"},
	{"K008", "diagnostics", "User errors carry registered repair guidance", "Report a registered diagnostic matching the exit code", "TestDiagnostics/TestDiagnosticsGuard/TestSpecDiagnostics/TestSpecDiagnosticsGuard/TestErrorGolden/TestErrorGoldenGuard"},
	{"K009", "vocabulary-names", "Each concept has one spelling", "Remove duplicate or synonymous keys", "TestVocabularyNames/TestVocabularyNamesGuard"},
	{"K010", "vocabulary-meaning", "Reused keys retain their value contract", "Use one type and meaning in every scope", "TestVocabularyMeaning/TestVocabularyMeaningGuard"},
	{"K011", "vocabulary-coverage", "Every key has an example and an E2E fixture", "Exercise the key in both spec collections", "TestVocabularyCoverage/TestVocabularyCoverageGuard"},
	{"K012", "vocabulary-golden", "Vocabulary changes must be reviewable", "Regenerate and review schema/vocabulary.txt", "TestVocabularyGolden/TestVocabularyGoldenGuard"},
	{"K001", "dependencies", "Application code is parseable and lives under internal; package edges are checked only by go-arch-lint and external bans only by depguard", "Fix the syntax or move the package under internal; change edges in .go-arch-lint.yml and bans in .golangci.yml", "TestDependencies/TestDependenciesGuard/TestArchitectureContract/TestDepguardContract"},
	{"K002", "sleep", "Engine waits must observe events, and the Linux driver polls in one place", "Use notifications, or poll in internal/driver/linux/poll_linux.go", "TestSleep/TestSleepGuard"},
	{"K004", "cgo", "Only the Darwin adapter needs cgo", "Move cgo into a Darwin driver file", "TestCGO/TestCGOGuard"},
	{"K005", "comments", "Comments use direct English", "Remove filler, stock phrases, non-English text and emoji", "TestComments/TestCommentsGuard"},
	{"K006", "test-names", "Tests belong to their implementation", "Extend the matching implementation test file", "TestNames/TestNamesGuard"},
	{"K007", "docs", "Exported contracts have named comments", "Start the doc comment with the identifier", "TestDocs/TestDocsGuard"},
}

var filler = regexp.MustCompile(`(?i)\b(robust|seamless|comprehensive|leverage|effortless|powerful|simply|just|in today.s (world|landscape)|in conclusion|in summary|it.s worth noting|look no further|happy coding|thank you again for considering|this document explains how to)\b`)
var badTest = regexp.MustCompile(`(_more|_extra|_cov|[0-9]+)_test\.go$`)

// Check examines one source file against the decision table.
func Check(root, path string, data []byte) map[string][]string {
	findings := map[string][]string{}
	add := func(id, detail string) { findings[id] = append(findings[id], path+": "+detail) }
	f, err := parser.ParseFile(token.NewFileSet(), path, data, parser.ParseComments)
	if err != nil {
		add("K001", err.Error())
		return findings
	}
	checkImports(path, f, add)
	checkPlatformWiring(path, f, add)
	checkComments(f, add)
	checkDiagnostics(path, f, add)
	checkDefaults(path, f, add)
	checkOutputs(path, f, add)
	checkExplainHints(path, f, add)
	checkValueRules(path, f, add)
	checkSizeLimits(path, f, add)
	checkWaitCondition(path, f, add)
	checkWorkdirJoins(path, f, add)
	checkRetiredCode(path, f, add)
	if strings.HasSuffix(path, "_test.go") {
		impl := strings.TrimSuffix(path, "_test.go") + ".go"
		if _, err := os.Stat(filepath.Join(root, impl)); err != nil || badTest.MatchString(path) {
			add("K006", "test has no matching implementation")
		}
	} else if !strings.HasPrefix(path, "internal/dev/") {
		checkDocs(f, add)
	}
	return findings
}

func checkImports(path string, f *ast.File, add func(string, string)) {
	aliases := map[string]string{}
	for _, imp := range f.Imports {
		name, _ := strconv.Unquote(imp.Path.Value)
		alias := filepath.Base(name)
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		aliases[alias] = name
		if name == "C" && (!strings.HasPrefix(path, "internal/driver/darwin/") || !strings.HasSuffix(path, "_darwin.go")) {
			add("K004", "cgo outside Darwin driver")
		}
	}
	checkWaits(path, aliases, f, add)
	if aliases["."] == "time" {
		add("K002", "dot-imported time hides waits")
	}
	if !strings.HasPrefix(path, "internal/") && f.Name.Name != "main" {
		add("K001", "application package outside internal")
	}
}

// specOrEngine reports whether path is a non-test source of the spec or engine package.
func specOrEngine(path string) bool {
	return (strings.HasPrefix(path, "internal/spec/") || strings.HasPrefix(path, "internal/engine/")) && !strings.HasSuffix(path, "_test.go")
}

// pollFile holds the Linux driver's only polling loop.
const pollFile = "internal/driver/linux/poll_linux.go"

// driverTimers start a hand-written polling loop in the Linux driver.
var driverTimers = map[string]bool{"NewTicker": true, "Tick": true, "NewTimer": true, "After": true, "AfterFunc": true}

// checkWaits rejects time.Sleep outside pollFile, and timers in the Linux driver outside pollFile.
func checkWaits(path string, aliases map[string]string, f *ast.File, add func(string, string)) {
	if path == pollFile {
		return
	}
	driver := strings.HasPrefix(path, "internal/driver/linux/") && !strings.HasSuffix(path, "_test.go")
	ast.Inspect(f, func(n ast.Node) bool {
		s, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if ident, ok := s.X.(*ast.Ident); !ok || aliases[ident.Name] != "time" {
			return true
		}
		switch {
		case s.Sel.Name == "Sleep":
			add("K002", "time.Sleep outside polling fallback")
		case driver && driverTimers[s.Sel.Name]:
			add("K002", "time."+s.Sel.Name+" outside poll; use poll in "+pollFile)
		}
		return true
	})
}

func checkComments(f *ast.File, add func(string, string)) {
	for _, group := range f.Comments {
		for _, c := range group.List {
			if filler.MatchString(c.Text) {
				add("K005", "filler or stock phrase")
			}
			for _, r := range c.Text {
				if (unicode.IsLetter(r) && r > unicode.MaxASCII) || (r >= 0x1f000 && r <= 0x1faff) || (r >= 0x2600 && r <= 0x27bf) || r == 0xfe0f {
					add("K005", "non-English text or emoji")
					break
				}
			}
		}
	}
}

func checkDocs(f *ast.File, add func(string, string)) {
	check := func(name string, doc *ast.CommentGroup) {
		if ast.IsExported(name) && (doc == nil || !strings.HasPrefix(doc.Text(), name+" ")) {
			add("K007", name+" lacks a named doc comment")
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncDecl:
			check(v.Name.Name, v.Doc)
		case *ast.GenDecl:
			checkDeclaration(v, check)
		case *ast.Field:
			for _, name := range v.Names {
				check(name.Name, v.Doc)
			}
		}
		return true
	})
}

// Scan collects violations across repository Go files.
func Scan(root string) (map[string][]string, error) {
	all := scanVocabulary(root)
	if issues := CheckDecisionTests(Decisions, os.DirFS(filepath.Join(root, "internal/dev/hygiene"))); len(issues) > 0 {
		all["K022"] = issues
	}
	if issues := scanAtago(root); len(issues) > 0 {
		all["K023"] = issues
	}
	if issues := CheckThirdparty(os.DirFS(filepath.Join(root, "e2e/thirdparty"))); len(issues) > 0 {
		all["K015"] = issues
	}
	if issues := scanKeyReferences(root); len(issues) > 0 {
		all["K027"] = issues
	}
	if issues := CheckRetiredDocuments(os.DirFS(root)); len(issues) > 0 {
		all["K026"] = append(all["K026"], issues...)
	}
	if issues := CheckErrorGolden(filepath.Join(root, ErrorFixtures), os.DirFS(filepath.Join(root, "internal/spec"))); len(issues) > 0 {
		all["K008"] = append(all["K008"], issues...)
	}
	if issues := CheckExpansionTable(spec.Vocabulary(), os.DirFS(filepath.Join(root, "internal/spec")), os.DirFS(filepath.Join(root, "internal/engine"))); len(issues) > 0 {
		all["K030"] = issues
	}
	confined, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = confined.Close() }()
	for _, dir := range sourceDirs {
		if err := scanSources(root, dir, confined, all); err != nil {
			return all, err
		}
	}
	return all, nil
}

// sourceDirs names the directories holding the repository's Go code.
var sourceDirs = []string{"cmd", "internal"}

func scanSources(root, dir string, confined *os.Root, all map[string][]string) error {
	return filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		// #nosec G304 -- The path is inside the repository scan or a test-owned directory.
		data, err := confined.ReadFile(rel)
		if err != nil {
			return err
		}
		for id, issues := range Check(root, filepath.ToSlash(rel), data) {
			all[id] = append(all[id], issues...)
		}
		return nil
	})
}

// Format renders a failure with its reason and repair.
func Format(id string, issues []string) string {
	for _, d := range Decisions {
		if d.ID == id {
			return fmt.Sprintf("%s %s: %s\nReason: %s\nFix: %s\n", id, d.Name, strings.Join(issues, "\n"), d.Reason, d.Fix)
		}
	}
	return ""
}

func checkDeclaration(decl *ast.GenDecl, check func(string, *ast.CommentGroup)) {
	for _, s := range decl.Specs {
		switch v := s.(type) {
		case *ast.TypeSpec:
			doc := v.Doc
			if doc == nil {
				doc = decl.Doc
			}
			check(v.Name.Name, doc)
		case *ast.ValueSpec:
			doc := v.Doc
			if doc == nil {
				doc = decl.Doc
			}
			for _, name := range v.Names {
				check(name.Name, doc)
			}
		}
	}
}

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

var timeUnits = map[string]bool{"Nanosecond": true, "Microsecond": true, "Millisecond": true, "Second": true, "Minute": true, "Hour": true}

// checkDefaults rejects engine and spec duration literals outside constant declarations.
func checkDefaults(path string, f *ast.File, add func(string, string)) {
	if !specOrEngine(path) {
		return
	}
	alias := ""
	for _, imp := range f.Imports {
		if name, _ := strconv.Unquote(imp.Path.Value); name == "time" {
			alias = "time"
			if imp.Name != nil {
				alias = imp.Name.Name
			}
		}
	}
	for _, decl := range f.Decls {
		if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.CONST {
			continue
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			s, ok := n.(*ast.SelectorExpr)
			if !ok || !timeUnits[s.Sel.Name] {
				return true
			}
			if ident, ok := s.X.(*ast.Ident); ok && ident.Name == alias {
				add("K017", "duration literal time."+s.Sel.Name+" outside the defaults constants")
			}
			return true
		})
	}
}

var fileCreators = map[string]bool{"Create": true, "WriteFile": true, "CreateTemp": true, "OpenFile": true}

// checkOutputs rejects engine file creation outside writeFile.
func checkOutputs(path string, f *ast.File, add func(string, string)) {
	if !strings.HasPrefix(path, "internal/engine/") || strings.HasSuffix(path, "_test.go") {
		return
	}
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "writeFile" && fn.Recv == nil {
			continue
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			s, ok := n.(*ast.SelectorExpr)
			if !ok || !fileCreators[s.Sel.Name] {
				return true
			}
			if ident, ok := s.X.(*ast.Ident); ok && ident.Name == "os" {
				add("K018", "os."+s.Sel.Name+" outside writeFile")
			}
			return true
		})
	}
}

// checkExplainHints keeps the literal explain command inside the diagnostic and CLI packages.
func checkExplainHints(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") || strings.HasPrefix(path, "internal/diag/") || strings.HasPrefix(path, "internal/cli/") || strings.HasPrefix(path, "internal/dev/") {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.Contains(lit.Value, "kago explain KGO") {
			add("K019", "hand-written explain hint")
		}
		return true
	})
}

// boundFields names every implementation field a vocabulary key binds.
var boundFields = func() map[string]bool {
	fields := map[string]bool{}
	for _, w := range spec.Vocabulary() {
		for _, field := range w.Bindings {
			fields[field] = true
		}
	}
	return fields
}()

// checkValueRules rejects range and enum checks of a bound field against literals in validate functions.
func checkValueRules(path string, f *ast.File, add func(string, string)) {
	if !specOrEngine(path) {
		return
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !strings.HasPrefix(fn.Name.Name, "validate") {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			b, ok := n.(*ast.BinaryExpr)
			if !ok || !valueComparison(b.Op) {
				return true
			}
			for _, pair := range [][2]ast.Expr{{b.X, b.Y}, {b.Y, b.X}} {
				if field := boundField(pair[0]); field != "" && nonzeroLiteral(pair[1]) {
					add("K020", fn.Name.Name+" compares "+field+" with a literal")
				}
			}
			return true
		})
	}
}

func valueComparison(op token.Token) bool {
	return op == token.LSS || op == token.GTR || op == token.LEQ || op == token.GEQ || op == token.NEQ
}

func boundField(e ast.Expr) string {
	for {
		switch v := e.(type) {
		case *ast.IndexExpr:
			e = v.X
		case *ast.StarExpr:
			e = v.X
		case *ast.ParenExpr:
			e = v.X
		case *ast.SelectorExpr:
			if boundFields[v.Sel.Name] {
				return v.Sel.Name
			}
			return ""
		default:
			return ""
		}
	}
}

func nonzeroLiteral(e ast.Expr) bool {
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.SUB {
		e = u.X
	}
	lit, ok := e.(*ast.BasicLit)
	return ok && lit.Value != `""` && lit.Value != "0" && lit.Value != "0.0"
}

// CheckDecisionTests requires every test a decision names to be a Test function in the hygiene tests.
func CheckDecisionTests(decisions []Decision, tests fs.FS) []string {
	names := map[string]bool{}
	paths, err := fs.Glob(tests, "*_test.go")
	if err != nil {
		return []string{err.Error()}
	}
	for _, path := range paths {
		data, err := fs.ReadFile(tests, path)
		if err != nil {
			return []string{err.Error()}
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, data, 0)
		if err != nil {
			return []string{err.Error()}
		}
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
				names[fn.Name.Name] = true
			}
		}
	}
	var issues []string
	for _, d := range decisions {
		for _, name := range strings.Split(d.Tests, "/") {
			if !names[name] {
				issues = append(issues, d.ID+" names missing test "+name)
			}
		}
	}
	return issues
}

// sizeLimits are the values of driver.MaxSide and driver.MaxPixels.
var sizeLimits = map[string]bool{"8192": true, "32000000": true}

// checkSizeLimits rejects the size limits written as literals outside the driver contract.
func checkSizeLimits(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") || path == "internal/driver/driver.go" || strings.HasPrefix(path, "internal/dev/") {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.INT && sizeLimits[strings.ReplaceAll(lit.Value, "_", "")] {
			add("K024", "size limit literal "+lit.Value)
		}
		return true
	})
}

// linuxDriver is the import path only Linux builds may use.
const linuxDriver = "github.com/nao1215/kago/internal/driver/linux"

// checkPlatformWiring rejects an import of the Linux driver from a file that also builds on other systems.
func checkPlatformWiring(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_linux.go") || strings.HasSuffix(path, "_linux_test.go") {
		return
	}
	for _, imp := range f.Imports {
		if name, _ := strconv.Unquote(imp.Path.Value); name != linuxDriver {
			continue
		}
		if !linuxOnly(f) {
			add("K025", "imports the Linux driver without a linux build constraint")
		}
	}
}

// linuxOnly reports whether the file's build constraint fails whenever linux is not set.
func linuxOnly(f *ast.File) bool {
	for _, group := range f.Comments {
		if group.Pos() > f.Package {
			break
		}
		for _, c := range group.List {
			if expr, err := constraint.Parse(c.Text); err == nil {
				return !expr.Eval(func(tag string) bool { return tag != "linux" })
			}
		}
	}
	return false
}

// conditionFields are the Wait fields that select its condition.
var conditionFields = map[string]bool{"Delay": true, "StableFor": true, "Screen": true, "File": true}

// conditionUsers are the engine functions that must branch on Wait.Condition().
var conditionUsers = []string{"wait", "measurementEnd"}

// checkWaitCondition rejects engine and spec branches on the condition fields
// outside Wait.Condition, and requires the engine's condition users to call it.
func checkWaitCondition(path string, f *ast.File, add func(string, string)) {
	if !specOrEngine(path) {
		return
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name == "Condition" && fn.Recv != nil {
			continue
		}
		calls := false
		ast.Inspect(fn, func(n ast.Node) bool {
			var conds []ast.Expr
			switch v := n.(type) {
			case *ast.IfStmt:
				conds = append(conds, v.Cond)
			case *ast.CaseClause:
				conds = append(conds, v.List...)
			case *ast.SelectorExpr:
				calls = calls || v.Sel.Name == "Condition"
			}
			for _, c := range conds {
				if field := conditionField(c); field != "" {
					add("K028", fn.Name.Name+" branches on the wait field "+field)
				}
			}
			return true
		})
		if in(conditionUsers, fn.Name.Name) && receiver(fn) == "execution" && !calls {
			add("K028", fn.Name.Name+" does not branch on Wait.Condition()")
		}
	}
}

// conditionField returns the first condition field an expression reads.
func conditionField(e ast.Expr) string {
	found := ""
	ast.Inspect(e, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectorExpr); ok && found == "" && conditionFields[s.Sel.Name] {
			found = s.Sel.Name
		}
		return found == ""
	})
	return found
}

// receiver names the type of a method's receiver, or "" for a function.
func receiver(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}
	t := fn.Recv.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	if ident, ok := t.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

// checkWorkdirJoins rejects engine code that joins a path onto the scenario
// workdir instead of resolving it through its kind's resolver.
func checkWorkdirJoins(path string, f *ast.File, add func(string, string)) {
	if !strings.HasPrefix(path, "internal/engine/") || strings.HasSuffix(path, "_test.go") {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		fun, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || fun.Sel.Name != "Join" {
			return true
		}
		if pkg, ok := fun.X.(*ast.Ident); !ok || pkg.Name != "filepath" {
			return true
		}
		if arg, ok := call.Args[0].(*ast.SelectorExpr); ok && arg.Sel.Name == "work" {
			add("K016", "joins a path onto the workdir; resolve it with execution.resolvePath")
		}
		return true
	})
}

// loadExpansions lists the functions that expand references while a spec
// loads, before any scenario defines ${workdir}, and why.
var loadExpansions = map[string]string{"checkSources": "loading reads each fixture source with ${specdir} and ${scenario} expanded, to report a missing source before a run"}

// CheckExpansionTable requires the spec and engine sources in dirs to expand
// references only through expandField with a literal key, and the keys
// expanded to be exactly the words whose Expands is set.
func CheckExpansionTable(words []spec.Word, dirs ...fs.FS) []string {
	expanded := map[string]bool{}
	var issues []string
	for _, dir := range dirs {
		paths, err := fs.Glob(dir, "*.go")
		if err != nil {
			return []string{err.Error()}
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			data, err := fs.ReadFile(dir, path)
			if err != nil {
				return []string{err.Error()}
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, data, 0)
			if err != nil {
				return []string{err.Error()}
			}
			issues = append(issues, expansionCalls(path, f, expanded)...)
		}
	}
	for _, w := range words {
		if w.Expands && !expanded[w.Key] {
			issues = append(issues, w.Key+" is marked Expands but the engine never expands it")
		}
		if !w.Expands && expanded[w.Key] {
			issues = append(issues, w.Key+" is expanded by the engine but not marked Expands")
		}
		delete(expanded, w.Key)
	}
	for key := range expanded {
		if key != "" {
			issues = append(issues, "expandField names "+key+", which is not a vocabulary key")
		}
	}
	return issues
}

// expansionCalls records the keys a file passes to expandField and reports
// expansions outside it.
func expansionCalls(path string, f *ast.File, expanded map[string]bool) []string {
	var issues []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			switch {
			case !ok:
			case sel.Sel.Name == "Expand" && fn.Name.Name != "expandField" && loadExpansions[fn.Name.Name] == "":
				issues = append(issues, path+": "+fn.Name.Name+" expands references outside expandField")
			case sel.Sel.Name == "expandField":
				lit, ok := call.Args[0].(*ast.BasicLit)
				key, _ := strconv.Unquote(litValue(lit, ok))
				if key == "" {
					issues = append(issues, path+": "+fn.Name.Name+" calls expandField without a literal key")
				}
				expanded[key] = true
			}
			return true
		})
	}
	return issues
}

// litValue returns the source text of a string literal, or "" for any other expression.
func litValue(lit *ast.BasicLit, ok bool) string {
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	return lit.Value
}

// ErrorFixtures is the repository directory of specs that each fail loading
// with one error, and of errors.golden, the first line each one prints.
const ErrorFixtures = "internal/dev/hygiene/testdata/errors"

// specSources are the spec package files that load and validate specs.
var specSources = []string{"spec.go", "vocabulary.go", "variables.go"}

// verb matches one fmt verb of a format string.
var verb = regexp.MustCompile(`%[-+# 0-9.]*[a-zA-Z]`)

// CheckErrorGolden loads every error fixture and compares its first line with
// errors.golden, and requires every message format of a validate or check
// function in the spec sources to occur in some golden line, so each spec
// error is shown with its code and source line.
func CheckErrorGolden(dir string, engineDir fs.FS) []string {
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
	for _, format := range specFormats(engineDir) {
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
// check functions of the spec sources; a format of verbs alone is skipped.
func specFormats(engineDir fs.FS) []string {
	var formats []string
	for _, name := range specSources {
		data, err := fs.ReadFile(engineDir, name)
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

// retiredText matches, as whole words, spellings kago used before release:
// the keys signal, until, app_ready, copy_files, args and files (as keys),
// and the variable {{work}}.
var retiredText = regexp.MustCompile(`(?i)(^|[^a-z0-9_.])(signal|until|app_ready|copy_files)([^a-z0-9_]|$)|\b(args|files):|\{\{work\}\}`)

// retiredIdentifier matches the words of a declared engine or diag identifier
// that name a retired key or a migration from old spellings.
var retiredIdentifier = regexp.MustCompile(`(?i)signal|until|appready|removed|retired|legacy|deprecated|renamed|migrat`)

// retiredPackages are the packages whose identifiers and strings users read in messages.
var retiredPackages = []string{"internal/spec/", "internal/engine/", "internal/diag/"}

// checkRetiredCode rejects retired words in the identifiers declared and the
// string literals written in the engine and diag packages.
func checkRetiredCode(path string, f *ast.File, add func(string, string)) {
	owned := false
	for _, prefix := range retiredPackages {
		owned = owned || strings.HasPrefix(path, prefix)
	}
	if !owned || strings.HasSuffix(path, "_test.go") {
		return
	}
	declare := func(ids ...*ast.Ident) {
		for _, id := range ids {
			if id != nil && retiredIdentifier.MatchString(id.Name) {
				add("K026", "identifier "+id.Name+" names a retired word")
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncDecl:
			declare(v.Name)
		case *ast.TypeSpec:
			declare(v.Name)
		case *ast.ValueSpec:
			declare(v.Names...)
		case *ast.Field:
			declare(v.Names...)
		case *ast.AssignStmt:
			if v.Tok == token.DEFINE {
				for _, lhs := range v.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						declare(id)
					}
				}
			}
		case *ast.BasicLit:
			if text, err := strconv.Unquote(v.Value); err == nil && v.Kind == token.STRING && retiredText.MatchString(text) {
				add("K026", "string "+v.Value+" names a retired word")
			}
		}
		return true
	})
}

// retiredDocuments are the documents and specs users and contributors read;
// schema/atago-alignment.txt is left out because it quotes atago's own meanings.
var retiredDocuments = []string{"AGENTS.md", "schema/vocabulary.txt", "schema/kago.schema.json", "examples/*.kago.yaml", "e2e/*.kago.yaml", "e2e/*/*.kago.yaml", "e2e/atago/snapshots/*.txt"}

// CheckRetiredDocuments rejects retired words in the repository's documents and specs.
func CheckRetiredDocuments(repo fs.FS) []string {
	var issues []string
	for _, pattern := range retiredDocuments {
		paths, err := fs.Glob(repo, pattern)
		if err != nil {
			return []string{err.Error()}
		}
		for _, path := range paths {
			data, err := fs.ReadFile(repo, path)
			if err != nil {
				return []string{err.Error()}
			}
			for i, line := range strings.Split(string(data), "\n") {
				if retiredText.MatchString(line) {
					issues = append(issues, fmt.Sprintf("%s:%d names a retired word: %s", path, i+1, strings.TrimSpace(line)))
				}
			}
		}
	}
	return issues
}

// keyReference matches a dotted key path such as app.ready.file or fixtures[].path.
var keyReference = regexp.MustCompile(`[a-z_]+(\[\])?(\.[a-z_]+(\[\])?)+`)

// CheckKeyReferences requires every dotted key path in texts that starts with
// an object key to continue with keys bound in that object's scope.
func CheckKeyReferences(words []spec.Word, kinds []spec.Kind, texts []string) []string {
	objects := map[string]string{}
	for _, k := range kinds {
		if objectKind(k) {
			objects[k.Name] = strings.TrimSuffix(k.Name, "[]")
		}
	}
	scopeOf := map[string]string{}
	bound := map[[2]string]string{}
	for _, w := range words {
		for scope := range w.Bindings {
			bound[[2]string{scope, w.Key}] = objects[w.Kind]
			if objects[w.Kind] != "" {
				scopeOf[w.Key] = objects[w.Kind]
			}
		}
	}
	var issues []string
	for _, text := range texts {
		for _, match := range keyReference.FindAllStringIndex(text, -1) {
			if match[0] > 0 && strings.ContainsAny(text[match[0]-1:match[0]], "%./-$") {
				continue
			}
			parts := strings.Split(strings.ReplaceAll(text[match[0]:match[1]], "[]", ""), ".")
			scope := scopeOf[parts[0]]
			for _, key := range parts[1:] {
				if scope == "" {
					break
				}
				next, ok := bound[[2]string{scope, key}]
				if !ok {
					issues = append(issues, fmt.Sprintf("%q names %s.%s, which the vocabulary does not bind", text[match[0]:match[1]], parts[0], key))
					break
				}
				scope = next
			}
		}
	}
	sort.Strings(issues)
	return issues
}

// scanKeyReferences checks the diagnostics, the vocabulary meanings and the
// string literals of the spec and engine packages.
func scanKeyReferences(root string) []string {
	var texts []string
	for _, e := range diag.All() {
		texts = append(texts, e.Summary, e.Detail, e.Fix)
	}
	for _, w := range spec.Vocabulary() {
		texts = append(texts, w.Meaning)
	}
	var paths []string
	for _, pkg := range []string{"internal/spec", "internal/engine"} {
		matches, err := filepath.Glob(filepath.Join(root, pkg, "*.go"))
		if err != nil {
			return []string{err.Error()}
		}
		paths = append(paths, matches...)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		// #nosec G304 -- The glob enumerates the repository's spec and engine sources.
		data, err := os.ReadFile(path)
		if err != nil {
			return []string{err.Error()}
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, data, 0)
		if err != nil {
			return []string{err.Error()}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if text, err := strconv.Unquote(lit.Value); err == nil {
					texts = append(texts, text)
				}
			}
			return true
		})
	}
	return CheckKeyReferences(spec.Vocabulary(), spec.Kinds(), texts)
}
