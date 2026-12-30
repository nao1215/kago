package hygiene

import (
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

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/spec"
)

// retiredText matches, as whole words, spellings kago used before release:
// the keys signal, app_ready, copy_files and args (as a key), and the variable
// {{work}}. until returned in v0.2.0 as the condition ending a record, and files
// names what a clipboard step copies.
var retiredText = regexp.MustCompile(`(?i)(^|[^a-z0-9_.])(signal|app_ready|copy_files)([^a-z0-9_]|$)|\bargs:|\{\{work\}\}`)

// retiredIdentifier matches the words of a declared engine or diag identifier
// that name a key dropped before release.
var retiredIdentifier = regexp.MustCompile(`(?i)signal|appready`)

// migrationIdentifier matches the words of an identifier that maps old
// spellings to new ones.
var migrationIdentifier = regexp.MustCompile(`(?i)removed|retired|legacy|deprecated|renamed|migrat`)

// deprecationFile is the one file that may map a key renamed after release to
// its new spelling, so a spec written for a released kago is rejected with a
// message naming the replacement. Keys dropped before release stay unnamed there.
const deprecationFile = "internal/spec/deprecated.go"

// retiredPackages are the packages whose identifiers and strings users read in messages.
var retiredPackages = []string{"internal/spec/", "internal/engine/", "internal/diag/"}

// checkRetiredCode rejects retired words in the identifiers declared and the
// string literals written in the spec, engine and diag packages, and
// migration words in their identifiers outside deprecationFile.
func checkRetiredCode(path string, f *ast.File, add func(string, string)) {
	owned := false
	for _, prefix := range retiredPackages {
		owned = owned || strings.HasPrefix(path, prefix)
	}
	if !owned || strings.HasSuffix(path, "_test.go") {
		return
	}
	migration := path != deprecationFile
	declare := func(ids ...*ast.Ident) {
		for _, id := range ids {
			if id != nil && (retiredIdentifier.MatchString(id.Name) || migration && migrationIdentifier.MatchString(id.Name)) {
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
var retiredDocuments = []string{"schema/vocabulary.txt", "schema/kago.schema.json", "e2e/*.kago.yaml", "e2e/*/*.kago.yaml", "e2e/atago/snapshots/*.txt"}

// checkRetiredDocuments rejects retired words in the repository's documents and specs.
func checkRetiredDocuments(repo fs.FS) []string {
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

// keyReference matches a dotted key path such as app.idle.file or fixtures[].path.
var keyReference = regexp.MustCompile(`[a-z_]+(\[\])?(\.[a-z_]+(\[\])?)+`)

// checkKeyReferences requires every dotted key path in texts that starts with
// an object key to continue with keys bound in that object's scope.
func checkKeyReferences(words []spec.Word, kinds []spec.Kind, texts []string) []string {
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
		// The deprecation table names the keys it replaces on purpose.
		if strings.HasSuffix(path, "_test.go") || strings.HasSuffix(filepath.ToSlash(path), deprecationFile) {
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
	return checkKeyReferences(spec.Vocabulary(), spec.Kinds(), texts)
}
