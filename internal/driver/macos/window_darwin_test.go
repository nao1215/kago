//go:build darwin

package macos

import (
	"image"
	"regexp"
	"testing"
)

func TestNextSubjectKeepsAnExistingSubject(t *testing.T) {
	windows := []appWindow{{id: 2, shown: true}, {id: 1}}
	if got := nextSubject(1, windows, nil); got != 1 {
		t.Fatalf("subject %d, want the hidden subject 1 kept", got)
	}
}

func TestNextSubjectTakesTheBottomMostMatchingDocumentWindow(t *testing.T) {
	windows := []appWindow{
		{id: 4, shown: true, title: "kago main"},
		{id: 3, shown: true, layer: 101, title: "kago main"},
		{id: 2, shown: true, title: "splash"},
		{id: 1, title: "kago main"},
	}
	if got := nextSubject(9, windows, regexp.MustCompile("main")); got != 4 {
		t.Fatalf("subject %d, want 4: shown, document layer, matching", got)
	}
	if got := nextSubject(0, windows, nil); got != 2 {
		t.Fatalf("subject %d, want the bottom-most shown document window 2", got)
	}
}

func TestStackLeavesOutWindowsBelowAndApart(t *testing.T) {
	target := appWindow{id: 2, client: image.Rect(0, 28, 100, 128), frame: image.Rect(0, 0, 100, 128)}
	windows := []appWindow{
		{id: 5, shown: true, frame: image.Rect(500, 500, 510, 510)},
		{id: 4, shown: true, frame: image.Rect(10, 40, 20, 50)},
		{id: 3, frame: image.Rect(10, 40, 20, 50)},
		target,
		{id: 1, shown: true, frame: image.Rect(0, 0, 100, 100)},
	}
	layers := stack(target, windows)
	if len(layers) != 2 || layers[0].id != 2 || layers[1].id != 4 {
		t.Fatalf("layers %+v, want the target and the shown overlapping window above it", layers)
	}
}

func TestEnvironmentReplacesOverriddenKeys(t *testing.T) {
	env := environment([]string{"A=1", "B=2"}, map[string]string{"B": "3"})
	if len(env) != 2 || env[0] != "A=1" || env[1] != "B=3" {
		t.Fatalf("environment %v", env)
	}
}
