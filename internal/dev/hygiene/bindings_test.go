package hygiene

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/spec"
)

func TestResolveGuard(t *testing.T) {
	kinds := spec.Kinds()
	for i, k := range kinds {
		if k.Name == "workdir_file" {
			kinds[i].Resolve = func(string, string) (string, error) { return "", fmt.Errorf("seeded refusal") }
		}
	}
	if len(checkResolve(spec.Vocabulary(), kinds, spec.Parse)) == 0 {
		t.Fatal("parse/run path drift accepted")
	}
	guard(t, "K016", "internal/engine/engine.go", "package engine\nimport \"path/filepath\"\nfunc (e *execution) quit() string { return filepath.Join(e.work, \"quit\") }")
	guard(t, "K016", "internal/engine/engine.go", "package engine\nimport \"path/filepath\"\nfunc (e *execution) quit() string { return filepath.Join(e.work.dir, \"quit\") }")
}

func TestBindingEquivalence(t *testing.T) {
	if issues := checkBindingEquivalence(spec.Vocabulary(), spec.Kinds(), spec.Parse); len(issues) > 0 {
		t.Fatal(strings.Join(issues, "\n"))
	}
	if issues := checkResolve(spec.Vocabulary(), spec.Kinds(), spec.Parse); len(issues) > 0 {
		t.Fatal(strings.Join(issues, "\n"))
	}
}

func TestBindingEquivalenceGuard(t *testing.T) {
	// A parser that rejects one timeout only inside settling stands for a value rule written outside the kind table.
	scoped := func(path string, data []byte) (*spec.Spec, error) {
		if bytes.Contains(data, []byte("settling: {timeout: 1s")) || bytes.Contains(data, []byte("stable_for: 1ns, timeout: 1s}")) {
			return nil, fmt.Errorf("seeded settling-only rule")
		}
		return spec.Parse(path, data)
	}
	issues := checkBindingEquivalence(spec.Vocabulary(), spec.Kinds(), scoped)
	if len(issues) == 0 || !strings.Contains(strings.Join(issues, "\n"), "timeout: value 1s") {
		t.Fatal("scope-specific value rule accepted", issues)
	}
	words := spec.Vocabulary()
	for i := range words {
		if words[i].Key == "timeout" {
			words[i].Kind = "missing"
		}
	}
	if len(checkBindingEquivalence(words, spec.Kinds(), spec.Parse)) == 0 {
		t.Fatal("reused key without boundary samples accepted")
	}
	// A scope without a spec template cannot be checked, which both checks report.
	unbound := []spec.Word{{Key: "file", Kind: "workdir_file", Bindings: map[string]string{"Wait": "File", "Nowhere": "File"}}}
	for name, issues := range map[string][]string{
		"equivalence": checkBindingEquivalence(unbound, spec.Kinds(), spec.Parse),
		"resolve":     checkResolve(unbound, spec.Kinds(), spec.Parse),
	} {
		if !strings.Contains(strings.Join(issues, "\n"), "file: no binding template for scope Nowhere") {
			t.Errorf("%s: scope without a template accepted: %q", name, issues)
		}
	}
}
