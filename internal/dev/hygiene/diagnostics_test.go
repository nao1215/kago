package hygiene

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nao1215/kago/internal/cli"
)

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
	if err := checkDiagnosticFile(repository(t)); err != nil {
		t.Fatal(err)
	}
}

func TestDiagnosticsGuard(t *testing.T) {
	guard(t, "K008", "internal/cli/cli.go", `package cli; import "fmt"; func bad(stderr io.Writer){fmt.Fprintln(stderr,"uncoded")}`)
	for _, message := range []string{"plain error", "KGO9999: unregistered", "KGO4002: wrong class"} {
		if CheckDiagnostic(3, message) == nil {
			t.Fatal("uncoded error accepted", message)
		}
	}
	want, err := DiagnosticCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if CheckDiagnosticCatalog(want, []byte("[]\n")) == nil {
		t.Fatal("catalogue drift accepted")
	}
}

func TestErrorGolden(t *testing.T) {
	root := repository(t)
	if issues := CheckErrorGolden(filepath.Join(root, ErrorFixtures), os.DirFS(filepath.Join(root, "internal/spec"))); len(issues) > 0 {
		t.Fatal(strings.Join(issues, "\n"))
	}
}

func TestErrorGoldenGuard(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		"errors.golden":   "bad.kago.yaml KGO2002: bad.kago.yaml:1: wrong\n",
		"bad.kago.yaml":   "version: '1'\nunknown: x\n",
		"valid.kago.yaml": "version: '1'\napp: {command: app, size: [1, 1]}\nscenarios: [{name: s, steps: [{key: x}]}]\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	specDir := fstest.MapFS{"validate.go": {Data: []byte("package spec\nfunc validateX() error { return fmt.Errorf(\"never shown %s\", x) }")}, "validate_test.go": {Data: []byte("package spec\nfunc checkY() error { return fmt.Errorf(\"test only %s\", x) }")}}
	issues := strings.Join(CheckErrorGolden(dir, specDir), "\n")
	for _, want := range []string{"bad.kago.yaml prints", "valid.kago.yaml loads without an error", `no error fixture shows "never shown %s"`} {
		if !strings.Contains(issues, want) {
			t.Fatal("accepted:", want, issues)
		}
	}
	if strings.Contains(issues, "test only") {
		t.Fatal("a test file's message was required in the golden:", issues)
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
