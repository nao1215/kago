package hygiene

import (
	"go/ast"
	"strings"
	"unicode"
)

// checkComments rejects filler, non-English text and emoji in comments.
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

// checkDocs asks every exported name for a doc comment that starts with it.
func checkDocs(f *ast.File, add func(string, string)) {
	check := func(name string, doc *ast.CommentGroup) {
		if ast.IsExported(name) && (doc == nil || !strings.HasPrefix(doc.Text(), name+" ")) {
			add("K007", name+" lacks a named doc comment")
		}
	}
	// A type parameter is no exported contract, whatever its case.
	parameters := map[*ast.Field]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncType:
			if v.TypeParams != nil {
				for _, field := range v.TypeParams.List {
					parameters[field] = true
				}
			}
		case *ast.TypeSpec:
			if v.TypeParams != nil {
				for _, field := range v.TypeParams.List {
					parameters[field] = true
				}
			}
		}
		return true
	})
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncDecl:
			check(v.Name.Name, v.Doc)
		case *ast.GenDecl:
			checkDeclaration(v, check)
		case *ast.Field:
			if parameters[v] {
				return true
			}
			for _, name := range v.Names {
				check(name.Name, v.Doc)
			}
		}
		return true
	})
}

// checkDeclaration checks the names a type, const or var declaration exports.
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
