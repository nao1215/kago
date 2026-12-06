package hygiene

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/nao1215/kago/internal/cli"
	"github.com/nao1215/kago/internal/engine"
)

func TestVocabularyNames(t *testing.T) {
	if issues := CheckVocabulary(engine.Vocabulary())["K009"]; len(issues) > 0 {
		t.Fatal(issues)
	}
}
func TestVocabularyNamesGuard(t *testing.T) {
	for _, key := range []string{"TIME_OUT", "deadline"} {
		words := engine.Vocabulary()
		w := words[0]
		w.Key = key
		words = append(words, w)
		if len(CheckVocabulary(words)["K009"]) == 0 {
			t.Fatal("accepted", key)
		}
	}
}
func TestVocabularyMeaning(t *testing.T) {
	if issues := CheckVocabulary(engine.Vocabulary())["K010"]; len(issues) > 0 {
		t.Fatal(issues)
	}
}
func TestVocabularyMeaningGuard(t *testing.T) {
	badKind := engine.Vocabulary()
	badKind[0].Kind = "integer"
	if len(CheckVocabulary(badKind)["K010"]) == 0 {
		t.Fatal("loader/schema drift accepted")
	}
	words := engine.Vocabulary()
	words[0].Bindings["App"] = "Size"
	if len(CheckVocabulary(words)["K010"]) == 0 {
		t.Fatal("conflicting types accepted")
	}
}
func TestVocabularyCoverage(t *testing.T) {
	for _, dir := range []string{"examples", "e2e"} {
		paths, err := filepath.Glob(filepath.Join(repository(t), dir, "*.kago.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		var sources [][]byte
		for _, path := range paths {
			// #nosec G304 -- The glob enumerates repository spec fixtures.
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := engine.Parse(path, data); err != nil {
				t.Fatal(err)
			}
			sources = append(sources, data)
		}
		if missing := CheckCoverage(engine.Vocabulary(), sources); len(missing) > 0 {
			t.Fatal(dir, missing)
		}
	}
}
func TestVocabularyCoverageGuard(t *testing.T) {
	if len(CheckCoverage(engine.Vocabulary(), [][]byte{[]byte("version: '1'\n")})) == 0 {
		t.Fatal("missing keys accepted")
	}
}
func TestVocabularyGolden(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repository(t), "schema/vocabulary.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckGolden(engine.VocabularyReference(), data); err != nil {
		t.Fatal(err)
	}
}
func TestVocabularyGoldenGuard(t *testing.T) {
	if CheckGolden(engine.VocabularyReference(), []byte("changed")) == nil {
		t.Fatal("drift accepted")
	}
}
func TestDiagnostics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.kago.yaml")
	if err := os.WriteFile(path, []byte("version: ["), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"unknown"}, {"run", "--bad"}, {"snapshot"}, {"explain", "KGO9999"}, {"fmt", path}, {"run", path}} {
		var out bytes.Buffer
		code := cli.Run(context.Background(), args, &out, &out)
		if code < 2 {
			t.Fatalf("fixture did not fail: %v", args)
		}
		if err := CheckDiagnostic(code, out.String()); err != nil {
			t.Fatal(args, err, out.String())
		}
	}
}
func TestDiagnosticsGuard(t *testing.T) {
	guard(t, "K008", "internal/cli/cli.go", `package cli; import "fmt"; func bad(stderr io.Writer){fmt.Fprintln(stderr,"uncoded")}`)
	for _, message := range []string{"plain error", "KGO9999: unregistered", "KGO4002: wrong class"} {
		if CheckDiagnostic(3, message) == nil {
			t.Fatal("uncoded error accepted", message)
		}
	}
}

func TestSpecDiagnostics(t *testing.T) {
	root := filepath.Join(repository(t), "e2e/atago")
	// #nosec G304 -- The path selects the repository atago contract fixture.
	data, err := os.ReadFile(filepath.Join(root, "cli.atago.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckSpecDiagnostics(data, os.DirFS(root)); err != nil {
		t.Fatal(err)
	}
}

func TestSpecDiagnosticsGuard(t *testing.T) {
	if CheckSpecDiagnostics([]byte("scenarios: []"), fstest.MapFS{}) == nil {
		t.Fatal("missing diagnostic contracts accepted")
	}
	data := []byte("scenarios: [{steps: [{assert: {exit_code: 2, stderr: {snapshot: error.txt}}}]}]")
	for _, text := range []string{"plain error", "KGO2001: no line", "KGO9999: bad.yaml:1: unknown"} {
		if CheckSpecDiagnostics(data, fstest.MapFS{"error.txt": {Data: []byte(text)}}) == nil {
			t.Fatal("invalid diagnostic snapshot accepted", text)
		}
	}
}
