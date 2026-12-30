package hygiene

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/nao1215/kago/internal/process"
)

// maxFileLines bounds a non-test Go file. After kago split its files by
// responsibility the longest was 496 lines, and each of the nine files above
// 600 lines held several responsibilities, so 500 lines keeps one
// responsibility per file and fails a file that grows a second.
const maxFileLines = 500

// maxTestFileLines bounds a Go test file. Tests hold fixtures and tables, so
// they run longer than their implementation; after the headless integration
// tests were split by area the longest test file held 736 lines.
const maxTestFileLines = 800

// checkFileSize rejects a Go file longer than maxFileLines, or a test file
// longer than maxTestFileLines.
func checkFileSize(path string, data []byte, add func(string, string)) {
	limit := maxFileLines
	if strings.HasSuffix(path, "_test.go") {
		limit = maxTestFileLines
	}
	if lines := bytes.Count(data, []byte("\n")); lines > limit {
		add("K031", fmt.Sprintf("%d lines exceed %d; split the file by responsibility", lines, limit))
	}
}

// platformTerm matches the names of the drivers' display stacks: X11 under
// labwc and Xwayland, Wayland under sway, and the Win32 calls and objects of
// the Windows driver. The protocol prefixes are lower case, so the XDG base
// directory variables pass, and the Win32 names are written as Win32 does.
var platformTerm = regexp.MustCompile(`(?i:\bWM_|\bX11\b|xwayland|labwc|sway|wlroots)|\bxdg_|\bwl_|\bHWND\b|\bWin32\b|\bSendInput\b|\bPrintWindow\b|\bBlockInput\b|JobObject\b`)

// checkPlatformTerms rejects display stack names in the strings of the spec,
// engine and diagnostics packages, whose messages, meanings and repairs hold
// for every driver.
func checkPlatformTerms(path string, f *ast.File, add func(string, string)) {
	if !specOrEngine(path) && (!strings.HasPrefix(path, "internal/diag/") || strings.HasSuffix(path, "_test.go")) {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if text, err := strconv.Unquote(lit.Value); err == nil && platformTerm.MatchString(text) {
				add("K033", "string "+lit.Value+" names the driver's display stack")
			}
		}
		return true
	})
}

// unixPackage names signals; a driver reaches it through kit.Stop.
const unixPackage = "golang.org/x/sys/unix"

// checkDriverParity rejects, in a driver, a driver.Exit it builds, a signal
// it names with unix.SignalName and an exit status it reads with OwnStatus:
// kit.Stop and process.Child.Ended do all three for every driver, so they
// report an application's end alike.
func checkDriverParity(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") || familyOf(path) == nil {
		return
	}
	aliases := importAliases(f)
	isExit := func(e ast.Expr) bool {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		x, ok := sel.X.(*ast.Ident)
		return ok && aliases[x.Name] == driverPackage && sel.Sel.Name == "Exit"
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CompositeLit:
			if isExit(v.Type) {
				add("K034", "builds driver.Exit; return kit.Stop's")
			}
		case *ast.ValueSpec:
			if isExit(v.Type) {
				add("K034", "declares a driver.Exit; return kit.Stop's")
			}
		case *ast.SelectorExpr:
			if x, ok := v.X.(*ast.Ident); ok && aliases[x.Name] == unixPackage && v.Sel.Name == "SignalName" {
				add("K034", "names a signal with unix.SignalName; kit.Stop reports it")
			}
			if v.Sel.Name == "OwnStatus" {
				add("K034", "reads the exit status with OwnStatus; kit.Stop reports it")
			}
		}
		return true
	})
}

// driverDirs hold, one directory each, the drivers and the parts only the
// drivers import.
var driverDirs = []string{"internal/driver/", "internal/driver/internal/"}

// CheckDriverFamily compares listed, the driver directories of goos that
// K002 and K025 cover, with the directories under driverDirs of fsys whose Go
// files all build only for goos, and reports each one missing from either side.
func CheckDriverFamily(fsys fs.FS, goos string, listed []string) []string {
	var dirs []string
	for _, parent := range driverDirs {
		entries, err := fs.ReadDir(fsys, strings.TrimSuffix(parent, "/"))
		if err != nil && (parent == driverDirs[0] || !errors.Is(err, fs.ErrNotExist)) {
			return []string{err.Error()}
		}
		for _, entry := range entries {
			if entry.IsDir() {
				dirs = append(dirs, parent+entry.Name()+"/")
			}
		}
	}
	var found []string
	for _, dir := range dirs {
		files, err := fs.Glob(fsys, dir+"*.go")
		if err != nil {
			return []string{err.Error()}
		}
		if len(files) > 0 && !slices.ContainsFunc(files, func(file string) bool {
			return !strings.HasSuffix(file, "_"+goos+".go") && !strings.HasSuffix(file, "_"+goos+"_test.go")
		}) {
			found = append(found, dir)
		}
	}
	var issues []string
	for _, dir := range found {
		if !slices.Contains(listed, dir) {
			issues = append(issues, dir+" holds only "+goos+" files but is not in driverFamilies")
		}
	}
	for _, dir := range listed {
		if !slices.Contains(found, dir) {
			issues = append(issues, dir+" is in driverFamilies but is not a directory of "+goos+" files")
		}
	}
	return issues
}

// driverPackage is the import path of the driver contract.
const driverPackage = "github.com/nao1215/kago/internal/driver"

// enginePackage is the import path of the engine, the only caller of the contract.
const enginePackage = "github.com/nao1215/kago/internal/engine"

// CheckDriverCalls type-checks the engine sources of the repository at root
// and returns every method of a driver interface the engine never selects.
func CheckDriverCalls(ctx context.Context, root string) ([]string, error) {
	exports, err := exportData(ctx, root, "./internal/engine")
	if err != nil {
		return nil, err
	}
	paths, err := filepath.Glob(filepath.Join(root, "internal/engine/*.go"))
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	lookup := func(path string) (io.ReadCloser, error) {
		file, ok := exports[path]
		if !ok {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		// #nosec G304 -- go list names the export data file in the build cache.
		return os.Open(file)
	}
	return UncalledMethods(fset, files, importer.ForCompiler(fset, "gc", lookup))
}

// exportData maps every package the pattern depends on to its export data file.
func exportData(ctx context.Context, root, pattern string) (map[string]string, error) {
	out, err := process.Run(ctx, root, os.Environ(), "go", "list", "-export", "-deps", "-f", "{{.ImportPath}}\t{{.Export}}", pattern)
	if err != nil {
		return nil, fmt.Errorf("go list: %w\n%s", err, out)
	}
	exports := map[string]string{}
	lines := bufio.NewScanner(bytes.NewReader(out))
	for lines.Scan() {
		if path, file, ok := strings.Cut(lines.Text(), "\t"); ok && file != "" {
			exports[path] = file
		}
	}
	return exports, lines.Err()
}

// UncalledMethods type-checks the engine files and returns, as Interface.Method,
// every method of an interface in the driver package that no selector in them reaches.
func UncalledMethods(fset *token.FileSet, files []*ast.File, imports types.Importer) ([]string, error) {
	info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
	engine, err := (&types.Config{Importer: imports}).Check(enginePackage, fset, files, info)
	if err != nil {
		return nil, err
	}
	// A method is the same object through every interface that embeds the
	// one declaring it, so a call through any counts.
	used := map[types.Object]bool{}
	for _, s := range info.Selections {
		if s.Obj().Pkg() != nil && s.Obj().Pkg().Path() == driverPackage {
			used[s.Obj()] = true
		}
	}
	var missing []string
	for _, imported := range engine.Imports() {
		if imported.Path() != driverPackage {
			continue
		}
		scope := imported.Scope()
		for _, name := range scope.Names() {
			// An interface type of the contract; a variable such as an error value is none.
			typeName, ok := scope.Lookup(name).(*types.TypeName)
			if !ok {
				continue
			}
			// A type constraint, such as the application constraint of kit.Stop, holds no value,
			// so no driver implements it as part of the contract.
			contract, ok := typeName.Type().Underlying().(*types.Interface)
			if !ok || !contract.IsMethodSet() {
				continue
			}
			for i := range contract.NumExplicitMethods() {
				if method := contract.ExplicitMethod(i); !used[method] {
					missing = append(missing, name+"."+method.Name()+" is never called by the engine; remove it from the driver contract")
				}
			}
		}
	}
	sort.Strings(missing)
	return missing, nil
}

// hostOSFile is the one file of the spec and the engine that reads the
// system kago runs on.
const hostOSFile = "internal/spec/platform.go"

// checkHostOS rejects runtime.GOOS in the spec and the engine outside
// hostOSFile: the code that follows a system's rules takes the host, so a
// test on Linux covers the Windows and macOS branches, which the unit tests
// never run on.
func checkHostOS(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") || path == hostOSFile || !strings.HasPrefix(path, "internal/spec/") && !strings.HasPrefix(path, "internal/engine/") && !strings.HasPrefix(path, "internal/gui/") {
		return
	}
	aliases := importAliases(f)
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "GOOS" {
			if x, ok := sel.X.(*ast.Ident); ok && aliases[x.Name] == "runtime" {
				add("K041", "reads runtime.GOOS; take the system from the host in "+hostOSFile)
			}
		}
		return true
	})
}

// checkDragPath rejects a drag interpolated by hand in a driver, a product
// over the step counter i divided by the step count: kit.DragPath gives
// every driver the same points.
func checkDragPath(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") || !strings.HasPrefix(path, "internal/driver/") || path == "internal/driver/internal/kit/drag.go" {
		return
	}
	isI := func(e ast.Expr) bool { id, ok := e.(*ast.Ident); return ok && id.Name == "i" }
	ast.Inspect(f, func(n ast.Node) bool {
		if q, ok := n.(*ast.BinaryExpr); ok && q.Op == token.QUO {
			if m, ok := q.X.(*ast.BinaryExpr); ok && m.Op == token.MUL && (isI(m.X) || isI(m.Y)) {
				add("K042", "interpolates a drag by hand; move through kit.DragPath")
			}
		}
		return true
	})
}

// checkClickGap rejects a driver constant named for the gap between the
// presses of a multi-click whose value is not kit.ClickGap.
func checkClickGap(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") || !strings.HasPrefix(path, "internal/driver/") || path == "internal/driver/internal/kit/click.go" {
		return
	}
	for _, decl := range f.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range value.Names {
				if !strings.Contains(strings.ToLower(name.Name), "clickgap") {
					continue
				}
				if i >= len(value.Values) || !isSelector(value.Values[i], "kit", "ClickGap") {
					add("K046", name.Name+" is not kit.ClickGap")
				}
			}
		}
	}
}

// checkPointerPoints rejects a driver that reads the Points of an input
// instead of taking them from kit.PointerPoints, which checks them.
func checkPointerPoints(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") || !strings.HasPrefix(path, "internal/driver/") || path == "internal/driver/internal/kit/input.go" {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Points" {
			add("K047", "reads Points; take them from kit.PointerPoints")
		}
		return true
	})
}

// checkTextKeys rejects a line break or tab character in a driver outside
// kit.TextKey, which decides the key each of them types.
func checkTextKeys(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") || !strings.HasPrefix(path, "internal/driver/") || path == "internal/driver/internal/kit/text.go" {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.CHAR && slices.Contains([]string{`'\n'`, `'\r'`, `'\t'`}, lit.Value) {
			add("K049", "names "+lit.Value+"; take its key from kit.TextKey")
		}
		return true
	})
}

// isSelector reports whether e is pkg.name.
func isSelector(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == pkg && sel.Sel.Name == name
}

// maxStructFields bounds the fields of a struct type. A struct past it holds
// several responsibilities, and each field it gains makes the split harder.
const maxStructFields = 16

// mirrorStructs names, as package directory and type, the structs whose
// fields mirror an outside vocabulary one to one, with the reason; they grow
// with that vocabulary.
var mirrorStructs = map[string]string{
	"internal/spec.Step":    "one field per step key of the spec vocabulary",
	"internal/result.Trace": "one field per key of a step in the JSON report",
}

// pendingSplit is the reason of every struct in pendingSplits.
const pendingSplit = "split pending (plan: structure review 2026-12-13)"

// pendingSplits caps, as package directory and type, the structs that hold
// more than maxStructFields fields at the count they hold, so none grows
// before it is split. A split lowers its entry or removes it.
var pendingSplits = map[string]int{
	"internal/dev/testapp.application": 37,
	"internal/dev/testapp.wlApp":       34,
	"internal/dev/testapp.cocoaApp":    34,
	"internal/dev/testapp.w32App":      20,
}

// checkStructSize rejects a struct type in a non-test file with more fields
// than maxStructFields or, for a struct in pendingSplits, than its cap. Each
// name of a field list counts, and an embedded field counts as one.
func checkStructSize(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") {
		return
	}
	dir := filepath.ToSlash(filepath.Dir(path))
	ast.Inspect(f, func(n ast.Node) bool {
		typeSpec, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		st, ok := typeSpec.Type.(*ast.StructType)
		if !ok {
			return true
		}
		name := dir + "." + typeSpec.Name.Name
		if _, ok := mirrorStructs[name]; ok {
			return true
		}
		fields := 0
		for _, field := range st.Fields.List {
			fields += max(len(field.Names), 1)
		}
		if limit, pending := pendingSplits[name]; pending {
			if fields > limit {
				add("K043", fmt.Sprintf("struct %s holds %d fields, over its cap of %d; %s", typeSpec.Name.Name, fields, limit, pendingSplit))
			}
		} else if fields > maxStructFields {
			add("K043", fmt.Sprintf("struct %s holds %d fields, over %d", typeSpec.Name.Name, fields, maxStructFields))
		}
		return true
	})
}
