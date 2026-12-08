//go:build windows

package windows

import (
	"regexp"
	"slices"
	"testing"

	win "golang.org/x/sys/windows"
)

// TestNextSubject checks the identity rule: an existing subject stays, also
// hidden; a gone one is replaced by the bottom-most shown window without an
// owner whose title matches.
func TestNextSubject(t *testing.T) {
	windows := []appWindow{
		{hwnd: 1, title: "dialog", owner: 9, shown: true},
		{hwnd: 2, title: "kago main", shown: true},
		{hwnd: 3, title: "kago main", shown: false},
		{hwnd: 4, title: "kago splash", shown: true},
	}
	for _, tc := range []struct {
		subject win.HWND
		exists  bool
		title   string
		want    win.HWND
	}{
		{subject: 3, exists: true, want: 3},
		{subject: 3, exists: false, want: 4},
		{subject: 0, exists: false, title: "main", want: 2},
		{subject: 7, exists: false, title: "^nothing$", want: 0},
	} {
		var title *regexp.Regexp
		if tc.title != "" {
			title = regexp.MustCompile(tc.title)
		}
		if got := nextSubject(tc.subject, tc.exists, windows, title); got != tc.want {
			t.Errorf("%+v: subject %d, want %d", tc, got, tc.want)
		}
	}
}

func TestEnvironmentIgnoresCase(t *testing.T) {
	env := environment([]string{"Path=C:\\old", "KEEP=1"}, map[string]string{"PATH": "C:\\new"})
	if slices.Contains(env, "Path=C:\\old") || !slices.Contains(env, "PATH=C:\\new") || !slices.Contains(env, "KEEP=1") {
		t.Fatal(env)
	}
}
