package hygiene

import (
	"testing"
	"testing/fstest"

	"github.com/nao1215/kago/internal/spec"
)

func TestRetiredVocabulary(t *testing.T) { rule(t, "K026") }

func TestRetiredVocabularyGuard(t *testing.T) {
	guard(t, "K026", "internal/engine/wait.go", "package engine\ntype signalHold struct{}")
	guard(t, "K026", "internal/engine/engine.go", "package engine\nfunc (e *execution) awaitScreen() { appReady := 1; _ = appReady }")
	guard(t, "K026", "internal/diag/diag.go", "package diag\nvar detail = \"a signal wait could not complete\"")
	guard(t, "K026", "internal/spec/vocabulary.go", "package spec\nvar removedKeys = map[string]string{\"after\": \"measure\"}")
	guard(t, "K026", "internal/spec/vocabulary.go", "package spec\nvar hint = \"write wait: {app_ready: true}\"")
	guard(t, "K026", deprecationFile, "package spec\nvar deprecatedKeys = map[string]string{\"app_ready\": \"screen\"}")
	guard(t, "K026", deprecationFile, "package spec\nfunc signalKey() {}")
	if got := Check(t.TempDir(), deprecationFile, []byte("package spec\nvar deprecatedKeys = map[string]string{\"stable\": \"stable_for\"}\nfunc warnRenamed(key string) {}")); len(got["K026"]) != 0 {
		t.Fatal("K026 rejected the deprecation table of a released key", got["K026"])
	}
	repo := fstest.MapFS{"schema/vocabulary.txt": {Data: []byte("Wait on an approved image (signal).\n")}, "e2e/rosier/a.kago.yaml": {Data: []byte("env: {HOME: '{{work}}/home'}\n")}}
	if len(CheckRetiredDocuments(repo)) != 2 {
		t.Fatal("retired words in documents accepted", CheckRetiredDocuments(repo))
	}
}

func TestKeyReferences(t *testing.T) { rule(t, "K027") }

func TestKeyReferencesGuard(t *testing.T) {
	for _, text := range []string{"wait.app_ready requires app.idle", "raise settling.quiet", "fixtures[].file is missing", "app.idle.value"} {
		if len(CheckKeyReferences(spec.Vocabulary(), spec.Kinds(), []string{text})) == 0 {
			t.Error("stale key reference accepted:", text)
		}
	}
	if issues := CheckKeyReferences(spec.Vocabulary(), spec.Kinds(), []string{"app.idle.file, fixtures[].from, rss_growth.record, shot.allow_blank, report.html, %s.stable_for"}); len(issues) > 0 {
		t.Fatal(issues)
	}
}
