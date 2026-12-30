package hygiene

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"strconv"
	"strings"

	"github.com/nao1215/kago/internal/spec"
)

// specOrEngine reports whether path is a non-test source of the spec or engine package.
func specOrEngine(path string) bool {
	return (strings.HasPrefix(path, "internal/spec/") || strings.HasPrefix(path, "internal/engine/")) && !strings.HasSuffix(path, "_test.go")
}

var timeUnits = map[string]bool{"Nanosecond": true, "Microsecond": true, "Millisecond": true, "Second": true, "Minute": true, "Hour": true}

// checkDefaults rejects engine and spec duration literals outside constant declarations.
func checkDefaults(path string, f *ast.File, add func(string, string)) {
	if !specOrEngine(path) {
		return
	}
	alias := ""
	for _, imp := range f.Imports {
		if stringLit(imp.Path) == "time" {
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

// filesPath holds the engine's file openers.
const filesPath = "internal/engine/files.go"

// fileOpeners are the functions of filesPath that may open a file by name:
// writeFile replaces outputs atomically. The engine opens a file for reading
// through fsutil.OpenRegular, which does not block on a FIFO.
var fileOpeners = map[string]bool{"writeFile": true}

// checkOutputs rejects engine file creation outside writeFile in filesPath.
func checkOutputs(path string, f *ast.File, add func(string, string)) {
	if !strings.HasPrefix(path, "internal/engine/") || strings.HasSuffix(path, "_test.go") {
		return
	}
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fileOpeners[fn.Name.Name] && fn.Recv == nil && path == filesPath {
			continue
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			s, ok := n.(*ast.SelectorExpr)
			if !ok || !fileCreators[s.Sel.Name] {
				return true
			}
			if ident, ok := s.X.(*ast.Ident); ok && ident.Name == "os" {
				add("K018", "os."+s.Sel.Name+" outside writeFile in "+filesPath+"; read through fsutil.OpenRegular")
			}
			return true
		})
	}
}

// regularOpenDir holds the one non-blocking open of a file for reading.
const regularOpenDir = "internal/fsutil/"

// checkRegularOpen rejects syscall.O_NONBLOCK outside regularOpenDir: a
// non-blocking open is how a reader avoids waiting on a FIFO, and
// fsutil.OpenRegular is the one place that does it.
func checkRegularOpen(path string, f *ast.File, add func(string, string)) {
	if strings.HasPrefix(path, regularOpenDir) || strings.HasSuffix(path, "_test.go") {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		s, ok := n.(*ast.SelectorExpr)
		if !ok || s.Sel.Name != "O_NONBLOCK" {
			return true
		}
		if ident, ok := s.X.(*ast.Ident); ok && ident.Name == "syscall" {
			add("K044", "syscall.O_NONBLOCK outside "+regularOpenDir+"; open through fsutil.OpenRegular")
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

// conditionFields are the Wait fields that select its condition.
var conditionFields = map[string]bool{"Delay": true, "Pixels": true, "Screen": true, "File": true, "Output": true}

// conditionUsers are the engine functions that must branch on Wait.Condition().
var conditionUsers = []string{"wait", "recordEnd"}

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
		if workdirExpr(call.Args[0]) {
			add("K016", "joins a path onto the workdir; resolve it with execution.resolvePath")
		}
		return true
	})
}

// workdirExpr reports an expression naming the scenario work directory: the
// workdir, as e.work, or its path, as e.work.dir.
func workdirExpr(e ast.Expr) bool {
	s, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if s.Sel.Name == "dir" {
		inner, ok := s.X.(*ast.SelectorExpr)
		return ok && inner.Sel.Name == "work"
	}
	return s.Sel.Name == "work"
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
				key := stringLit(call.Args[0])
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

// stringLit returns the value of a string literal, or "" for any other
// expression. The parser accepted the literal, so it unquotes; a literal that
// does not reads as no literal, which every caller rejects or skips.
func stringLit(e ast.Expr) string {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	text, err := strconv.Unquote(lit.Value)
	if err != nil {
		return ""
	}
	return text
}

// inputFields are the Step fields that select its input; Step.Input reads them.
var inputFields = map[string]bool{"Key": true, "Type": true, "Click": true, "Move": true, "Drag": true, "Wheel": true}

// checkStepWalk rejects, outside the spec package, a walk into a repeat's
// steps and a condition that lists the input fields of a step: code that
// walks steps by hand missed the inputs of a burst, so steps are walked with
// spec.EachStep and an input is told by Step.Input.
func checkStepWalk(path string, f *ast.File, add func(string, string)) {
	if strings.HasPrefix(path, "internal/spec/") || strings.HasSuffix(path, "_test.go") || !strings.HasSuffix(path, ".go") {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.SelectorExpr:
			if inner, ok := v.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "Repeat" && v.Sel.Name == "Steps" {
				add("K038", "walks Repeat.Steps by hand; use spec.EachStep")
			}
		case *ast.BinaryExpr:
			if v.Op == token.LOR && len(inputFieldTests(v)) > 1 {
				add("K038", "lists the input fields of a step; use Step.Input().Kind")
				return false
			}
		}
		return true
	})
}

// inputFieldTests returns the input fields e tests as set, as in step.Key != nil;
// the fields are pointers and slices.
func inputFieldTests(e ast.Expr) map[string]bool {
	fields := map[string]bool{}
	ast.Inspect(e, func(n ast.Node) bool {
		b, ok := n.(*ast.BinaryExpr)
		if !ok || b.Op != token.NEQ {
			return true
		}
		s, field := b.X.(*ast.SelectorExpr)
		id, null := b.Y.(*ast.Ident)
		if field && null && inputFields[s.Sel.Name] && id.Name == "nil" {
			fields[s.Sel.Name] = true
		}
		return true
	})
	return fields
}

// formatCalls are the fmt functions whose arguments end up in a message.
var formatCalls = map[string]bool{"Errorf": true, "Sprintf": true, "Fprintf": true, "Printf": true}

// checkOutputQuote rejects a format call that passes a driver's whole
// application log, appLog.String(): the log retains up to a megabyte, so a
// message quotes its end with Log.Tail. Inspect state maps keep the whole log.
func checkOutputQuote(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") || !strings.HasSuffix(path, ".go") {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fn, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !formatCalls[fn.Sel.Name] {
			return true
		}
		if pkg, ok := fn.X.(*ast.Ident); !ok || pkg.Name != "fmt" {
			return true
		}
		for _, arg := range call.Args {
			if wholeLog(arg) {
				add("K039", "quotes the whole application log; use appLog.Tail()")
			}
		}
		return true
	})
}

// wholeLog reports whether e is a call of String on a field named appLog.
func wholeLog(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "String" {
		return false
	}
	switch x := sel.X.(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name == "appLog"
	case *ast.Ident:
		return x.Name == "appLog"
	}
	return false
}

// engineCapture is the one engine file that captures from the device
// itself; everything else captures through execution.capture.
const engineCapture = "internal/engine/frames.go"

// checkEngineCapture rejects an engine file that captures from the device
// directly: such a capture neither counts as the screen's frame for the
// stale-frame judgement nor goes into the flight recording.
func checkEngineCapture(path string, f *ast.File, add func(string, string)) {
	if !strings.HasPrefix(path, "internal/engine/") || strings.HasSuffix(path, "_test.go") || path == engineCapture {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Capture" {
			if device, ok := sel.X.(*ast.SelectorExpr); ok && device.Sel.Name == "device" {
				add("K048", "captures from the device directly; capture through execution.capture")
			}
		}
		return true
	})
}
