package spec

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/diag"
)

func TestRemovedVocabulary(t *testing.T) {
	for _, step := range []string{"stable: {quiet: 1s}", "ready: {}", "until: {shot: initial}", "double_click: [1, 1]", "right_click: [1, 1]", "wait: 1s", "wait: {for: 500}", "wait: {ready: false}", "wait: {delay: 1s, stable_for: 1s}", "wait: {stable: 1s}", "wait: {for: 1s}", "click: [1, 1], count: 2"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("shot: initial"), []byte(step))
		if _, err := Parse("removed.kago.yaml", source); err == nil {
			t.Fatal(step)
		}
	}
}

func TestWindowVocabulary(t *testing.T) {
	for _, target := range []string{"active", "subject"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("shot: initial"), []byte("shot: initial\n        window: "+target))
		spec, err := Parse("window.kago.yaml", source)
		if err != nil {
			t.Fatal(err)
		}
		formatted, err := Format(spec)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse(spec.Path, formatted)
		if err != nil || !reflect.DeepEqual(spec, again) {
			t.Fatal("window round trip", err)
		}
	}
	for _, target := range []string{"focused", "42", "true", "{}", "''"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("shot: initial"), []byte("shot: initial\n        window: "+target))
		if _, err := Parse("window.kago.yaml", source); err == nil {
			t.Fatalf("accepted window %s", target)
		}
	}
}

func TestCaptureAndStartupVocabulary(t *testing.T) {
	for _, patch := range []string{"timeout: 45s", "window_title: '^Demo$'"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("app: {"), []byte("app: {"+patch+", "))
		if _, err := Parse("startup.kago.yaml", source); err != nil {
			t.Fatal(err)
		}
	}
	for _, shot := range []string{"{name: initial, allow_blank: true}", "{name: initial, allow_blank: false}"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("shot: initial"), []byte("shot: "+shot))
		if _, err := Parse("blank.kago.yaml", source); err != nil {
			t.Fatal(err)
		}
	}
	for _, patch := range []string{"timeout: 0s", "window_title: '['"} {
		source := bytes.ReplaceAll([]byte(minimalSpec), []byte("app: {"), []byte("app: {"+patch+", "))
		if _, err := Parse("startup.kago.yaml", source); err == nil {
			t.Fatal("accepted", patch)
		}
	}
}

// TestRetiredSpellings rejects keys kago spelled differently before release as
// any unknown key, and reads {{work}} as ordinary text.
func TestRetiredSpellings(t *testing.T) {
	for _, patch := range []string{
		"app: {command: app, args: [x], size: [320, 240]}",
		"app: {command: app, signal: {file: r, value: idle}, size: [320, 240]}",
		"app: {command: app, files: {a: b}, size: [320, 240]}",
		"app: {command: app, copy_files: {a: b}, size: [320, 240]}",
	} {
		source := strings.Replace(minimalSpec, "app: {command: app, size: [320, 240]}", patch, 1)
		_, err := Parse("retired.kago.yaml", []byte(source))
		if code, _ := diag.Of(err); code != diag.Spec || !strings.Contains(err.Error(), "unknown key") {
			t.Errorf("%s: %v", patch, err)
		}
	}
	source := strings.Replace(minimalSpec, "app: {command: app, size: [320, 240]}", "app: {command: app, size: [320, 240], env: {HOME: '{{work}}/home'}}", 1)
	spec, err := Parse("work.kago.yaml", []byte(source))
	if err != nil || spec.App.Env["HOME"] != "{{work}}/home" {
		t.Fatal(spec, err)
	}
}
