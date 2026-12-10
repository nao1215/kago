package hygiene

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nao1215/kago/internal/spec"
)

// The files go tool kagodev generate writes, besides schema/since.json.
const (
	// VocabularyPath is the reviewed listing of every key.
	VocabularyPath = "schema/vocabulary.txt"
	// SchemaPath is the JSON Schema for editors.
	SchemaPath = "schema/kago.schema.json"
)

// generators are the generated files with the functions that make them from
// the repository at root. kagodev generate writes them and each rule
// compares its file with them, so the two cannot list different files.
var generators = []struct {
	path string
	make func(root string) ([]byte, error)
}{
	{SchemaPath, func(string) ([]byte, error) { return spec.JSONSchema() }},
	{VocabularyPath, func(string) ([]byte, error) { return spec.VocabularyReference(), nil }},
	{DiagnosticsPath, func(string) ([]byte, error) { return DiagnosticCatalog() }},
	{AlignmentPath, func(root string) ([]byte, error) {
		snapshot, err := LoadAtago(root)
		if err != nil {
			return nil, err
		}
		return AtagoAlignment(spec.Vocabulary(), snapshot), nil
	}},
}

// Generated returns every generated file of the repository at root by its
// repository-relative path.
func Generated(root string) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, g := range generators {
		data, err := g.make(root)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", g.path, err)
		}
		files[g.path] = data
	}
	return files, nil
}

// generated returns the content the generated file at path should hold.
func generated(root, path string) ([]byte, error) {
	for _, g := range generators {
		if g.path == path {
			return g.make(root)
		}
	}
	return nil, fmt.Errorf("%s is not a generated file", path)
}

// checkGenerated compares schema/vocabulary.txt and schema/kago.schema.json
// with the engine's output, and requires schema/since.json to hold exactly
// their keys and the registered diagnostics.
func checkGenerated(root string) error {
	for _, name := range []string{VocabularyPath, SchemaPath} {
		want, err := generated(root, name)
		if err != nil {
			return err
		}
		// #nosec G304 -- The generated references are inside the repository being checked.
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return err
		}
		if err := CheckGolden(want, got); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	vocabulary, catalog, err := CurrentSinceSources()
	if err != nil {
		return err
	}
	// #nosec G304 -- The release record is inside the repository being checked.
	since, err := os.ReadFile(filepath.Join(root, SincePath))
	if err != nil {
		return err
	}
	if issues := CheckSince(since, vocabulary, catalog); len(issues) > 0 {
		return errors.New(strings.Join(issues, "\n"))
	}
	return nil
}
