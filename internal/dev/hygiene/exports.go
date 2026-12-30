package hygiene

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/process"
)

// exportsAllowPath lists, as package.Name with a reason, the exported names of
// the product packages that no other package uses but stay exported.
const exportsAllowPath = ".exported-allow"

// productPrefix holds the packages whose exported names K045 counts; the
// development tools under internal/dev are left out.
const productPrefix = modulePath + "/internal/"

// exportSystems are the systems a name may be used from: a name the Windows
// driver uses from a shared package counts as used.
var exportSystems = []string{"linux", "windows", "darwin"}

// sourcePackage is one package of the module as K045 type-checks it: its
// files, the files of its in-package tests and those of its external tests.
type sourcePackage struct {
	path                         string
	files, testFiles, xTestFiles []*ast.File
}

// unusedExports type-checks pkgs, which must come in dependency order, and
// returns as path.Name every exported package-level name of a package under
// productPrefix that no other package, tests included, uses. Fields and
// methods are not counted: encoders, reflection and interfaces reach them.
func unusedExports(fset *token.FileSet, pkgs []sourcePackage, imports types.Importer) ([]string, error) {
	_, unused, err := exportUse(fset, pkgs, imports)
	return unused, err
}

// exportUse returns the exported names unusedExports counts and those of them
// no other package uses.
func exportUse(fset *token.FileSet, pkgs []sourcePackage, imports types.Importer) (declared, unused []string, err error) {
	u := &exportUser{fset: fset, imports: imports, checked: map[string]*types.Package{}, tested: map[string]*types.Package{}, declared: map[string]bool{}, used: map[string]bool{}}
	for _, sp := range pkgs {
		if err := u.checkPackage(sp); err != nil {
			return nil, nil, err
		}
	}
	// A test may import a package that comes later in dependency order, as
	// the engine's tests import the report writer, so the tests are checked
	// once every package is.
	for _, sp := range pkgs {
		if err := u.checkTests(sp); err != nil {
			return nil, nil, err
		}
	}
	for _, sp := range pkgs {
		if err := u.checkExternalTests(sp); err != nil {
			return nil, nil, err
		}
	}
	for name := range u.declared {
		short := strings.TrimPrefix(name, modulePath+"/")
		declared = append(declared, short)
		if !u.used[name] {
			unused = append(unused, short)
		}
	}
	slices.Sort(declared)
	slices.Sort(unused)
	return declared, unused, nil
}

// exportUser type-checks the packages of the module in dependency order and
// records the exported names they declare and the ones others use.
type exportUser struct {
	fset    *token.FileSet
	imports types.Importer
	// checked holds each package as its own files build it, tested as its
	// in-package tests extend it for its external tests.
	checked, tested map[string]*types.Package
	declared, used  map[string]bool
}

// checkPackage type-checks a package and records the names a product
// package declares.
func (u *exportUser) checkPackage(sp sourcePackage) error {
	p, err := u.check(sp.path, sp.files, nil)
	if err != nil {
		return err
	}
	u.checked[sp.path] = p
	if product(sp.path) && p.Name() != "main" {
		for _, name := range p.Scope().Names() {
			if token.IsExported(name) {
				u.declared[sp.path+"."+name] = true
			}
		}
	}
	return nil
}

// checkTests type-checks a package with its in-package tests.
func (u *exportUser) checkTests(sp sourcePackage) error {
	if len(sp.testFiles) == 0 {
		return nil
	}
	t, err := u.check(sp.path, append(slices.Clone(sp.files), sp.testFiles...), nil)
	u.tested[sp.path] = t
	return err
}

// checkExternalTests type-checks a package's external tests against the
// package as its in-package tests extend it.
func (u *exportUser) checkExternalTests(sp sourcePackage) error {
	if len(sp.xTestFiles) == 0 {
		return nil
	}
	own := map[string]*types.Package{}
	if t, ok := u.tested[sp.path]; ok {
		own[sp.path] = t
	}
	_, err := u.check(sp.path+"_test", sp.xTestFiles, own)
	return err
}

// check type-checks files as the package at path, importing own first, then
// the packages checked so far, and records the names they use from others.
func (u *exportUser) check(path string, files []*ast.File, own map[string]*types.Package) (*types.Package, error) {
	from := importerFunc(func(dep string) (*types.Package, error) {
		if p, ok := own[dep]; ok {
			return p, nil
		}
		if p, ok := u.checked[dep]; ok {
			return p, nil
		}
		return u.imports.Import(dep)
	})
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}}
	p, err := (&types.Config{Importer: from}).Check(path, u.fset, files, info)
	if err != nil {
		return nil, fmt.Errorf("type-check %s: %w", path, err)
	}
	self := strings.TrimSuffix(path, "_test")
	for _, obj := range info.Uses {
		if obj.Pkg() != nil && obj.Pkg().Path() != self && obj.Parent() == obj.Pkg().Scope() {
			u.used[obj.Pkg().Path()+"."+obj.Name()] = true
		}
	}
	return p, nil
}

// product reports a package of kago itself rather than a development tool.
func product(path string) bool {
	return strings.HasPrefix(path, productPrefix) && !strings.HasPrefix(path, productPrefix+"dev/")
}

// importerFunc adapts a function to types.Importer.
type importerFunc func(path string) (*types.Package, error)

// Import returns the package at path.
func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }

// exportsTimeout bounds checkExports.
const exportsTimeout = 5 * time.Minute

// checkExports reports the exported names that every system of
// exportSystems whose build declares them leaves unused, unless
// exportsAllowPath lists them, and the listed names some system uses again.
func checkExports(ctx context.Context, root string) ([]string, error) {
	allow, err := readAllow(filepath.Join(root, exportsAllowPath))
	if err != nil {
		return nil, err
	}
	declaring := map[string]int{}
	unusedOn := map[string]int{}
	for _, goos := range exportSystems {
		declared, unused, err := systemExportUse(ctx, root, goos)
		if err != nil {
			return nil, err
		}
		for _, name := range declared {
			declaring[name]++
		}
		for _, name := range unused {
			unusedOn[name]++
		}
	}
	var issues []string
	for name, n := range unusedOn {
		// A package every system builds is unused only when no system's
		// drivers use it; one only Windows builds counts Windows alone.
		if n == declaring[name] && !allow[name] {
			issues = append(issues, name+" is exported but no other package uses it; unexport it")
		}
	}
	for name := range allow {
		if n, ok := unusedOn[name]; !ok || n != declaring[name] {
			issues = append(issues, name+" is used outside its package or gone; remove it from "+exportsAllowPath)
		}
	}
	slices.Sort(issues)
	return issues, nil
}

// listed is the part of go list -json K045 reads.
type listed struct {
	ImportPath, Name, Dir, Export, ForTest string
	GoFiles, TestGoFiles, XTestGoFiles     []string
	Module                                 *struct{ Path string }
}

// decodeListed reads the packages go list -json printed. The lines the go
// command writes to its standard error, which process.Run returns with the
// output, start with "go: " and are skipped: one line per module it
// downloads when the module cache lacks it.
func decodeListed(out []byte) ([]listed, error) {
	var kept bytes.Buffer
	for line := range bytes.Lines(out) {
		if !bytes.HasPrefix(line, []byte("go: ")) {
			kept.Write(line)
		}
	}
	var pkgs []listed
	decoder := json.NewDecoder(&kept)
	for {
		var p listed
		if err := decoder.Decode(&p); errors.Is(err, io.EOF) {
			return pkgs, nil
		} else if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
}

// listEnvironment is environ with GOOS set to goos, cgo off and any
// -overlay left out of GOFLAGS. K045 parses the files go list names from
// disk, and an overlay can name files that only it holds: a mutation tester
// adds its own test file that way.
func listEnvironment(environ []string, goos string) []string {
	overrides := map[string]string{"GOOS": goos, "CGO_ENABLED": "0"}
	for _, entry := range environ {
		if value, ok := strings.CutPrefix(entry, "GOFLAGS="); ok {
			var kept []string
			for _, flag := range strings.Fields(value) {
				if !strings.HasPrefix(strings.TrimLeft(flag, "-"), "overlay=") {
					kept = append(kept, flag)
				}
			}
			overrides["GOFLAGS"] = strings.Join(kept, " ")
		}
	}
	return process.Environment(environ, overrides)
}

// systemExportUse loads the module's packages as goos builds them and
// returns exportUse of them.
func systemExportUse(ctx context.Context, root, goos string) (declared, unused []string, err error) {
	out, err := process.Run(ctx, root, listEnvironment(os.Environ(), goos), "go", "list", "-e", "-tags=e2e", "-export", "-deps", "-test", "-json=ImportPath,Name,Dir,Export,ForTest,GoFiles,TestGoFiles,XTestGoFiles,Module", "./...")
	if err != nil {
		return nil, nil, fmt.Errorf("go list (GOOS=%s): %w\n%s", goos, err, out)
	}
	all, err := decodeListed(out)
	if err != nil {
		return nil, nil, fmt.Errorf("go list (GOOS=%s): %w", goos, err)
	}
	exports := map[string]string{}
	var pkgs []listed
	for _, p := range all {
		if p.Export != "" && p.ForTest == "" {
			exports[p.ImportPath] = p.Export
		}
		if p.Module != nil && p.Module.Path == modulePath && p.ForTest == "" && !strings.ContainsAny(p.ImportPath, " ") && !strings.HasSuffix(p.ImportPath, ".test") {
			pkgs = append(pkgs, p)
		}
	}
	fset := token.NewFileSet()
	parse := func(dir string, names []string) ([]*ast.File, error) {
		files := make([]*ast.File, 0, len(names))
		for _, name := range names {
			f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
			if err != nil {
				return nil, err
			}
			files = append(files, f)
		}
		return files, nil
	}
	sources := make([]sourcePackage, 0, len(pkgs))
	for _, p := range pkgs {
		sp := sourcePackage{path: p.ImportPath}
		if sp.files, err = parse(p.Dir, p.GoFiles); err != nil {
			return nil, nil, err
		}
		if sp.testFiles, err = parse(p.Dir, p.TestGoFiles); err != nil {
			return nil, nil, err
		}
		if sp.xTestFiles, err = parse(p.Dir, p.XTestGoFiles); err != nil {
			return nil, nil, err
		}
		sources = append(sources, sp)
	}
	lookup := func(path string) (io.ReadCloser, error) {
		file, ok := exports[path]
		if !ok {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		// #nosec G304 -- go list names the export data file in the build cache.
		return os.Open(file)
	}
	return exportUse(fset, sources, importer.ForCompiler(fset, "gc", lookup))
}

// readAllow reads an exception list of package.Name | reason lines.
func readAllow(path string) (map[string]bool, error) {
	// #nosec G304 -- The path is the repository's own exception list.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	allow := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, reason, ok := strings.Cut(line, "|")
		if !ok || strings.TrimSpace(reason) == "" {
			return nil, fmt.Errorf("%s: exception lacks a reason: %s", filepath.Base(path), line)
		}
		allow[strings.TrimSpace(name)] = true
	}
	return allow, nil
}
