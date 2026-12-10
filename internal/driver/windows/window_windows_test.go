//go:build windows

package windows

import (
	"regexp"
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

// TestOwnedBy follows the owner chain from a dialog to the window it holds,
// through an owned window between them, and stops at the end of a chain
// or after a cycle.
func TestOwnedBy(t *testing.T) {
	owners := map[win.HWND]win.HWND{3: 2, 2: 1, 5: 6, 6: 5}
	owner := func(w win.HWND) win.HWND { return owners[w] }
	for _, c := range []struct {
		w, target win.HWND
		want      bool
	}{
		{3, 2, true},  // owned directly
		{3, 1, true},  // through an owned window
		{1, 3, false}, // an owner is not owned by what it owns
		{4, 1, false}, // no owner
		{5, 1, false}, // a cycle ends at the bound
	} {
		if got := ownedBy(c.w, c.target, owner); got != c.want {
			t.Errorf("ownedBy(%d, %d) = %t, want %t", c.w, c.target, got, c.want)
		}
	}
}
