package artifact

import (
	"path/filepath"
	"testing"
)

// TestLayoutSharesADirectoryPerPlatformSizeAndScale names the approved
// images beside the spec and their copy in the artifacts directory alike,
// and keeps a scale's images apart.
func TestLayoutSharesADirectoryPerPlatformSizeAndScale(t *testing.T) {
	approved, copied, trace := Layout(filepath.Join("specs", "app.kago.yaml"), "out", "linux", []int{640, 480}, "", "opens")
	if want := filepath.Join("specs", Screens, "linux-640x480", "opens"); approved != want {
		t.Fatalf("approved %q, want %q", approved, want)
	}
	if want := filepath.Join("out", Screens, "linux-640x480", "opens"); copied != want {
		t.Fatalf("copied %q, want %q", copied, want)
	}
	if want := filepath.Join("out", "opens"); trace != want {
		t.Fatalf("trace %q, want %q", trace, want)
	}
	if approved, _, _ := Layout("app.kago.yaml", "out", "windows", []int{640, 480}, "@125", "opens"); approved != filepath.Join(Screens, "windows-640x480@125", "opens") {
		t.Fatalf("scaled approved %q", approved)
	}
}

func TestIsSpec(t *testing.T) {
	for path, want := range map[string]bool{"a.kago.yaml": true, "a.kago.yml": true, "a.yaml": false, "kago.yaml": false, "a.kago.yaml.bak": false} {
		if IsSpec(path) != want {
			t.Errorf("IsSpec(%q) = %v", path, !want)
		}
	}
}

func TestAttempt(t *testing.T) {
	if got := Attempt("opens", 2); got != "opens.attempt-2" {
		t.Fatalf("Attempt = %q", got)
	}
}
