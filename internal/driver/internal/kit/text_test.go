package kit

import "testing"

// TestTextKey types line breaks and tabs as their keys and every other
// character, a space and a non-ASCII letter included, as text.
func TestTextKey(t *testing.T) {
	for r, want := range map[rune]string{'\n': "enter", '\r': "enter", '\t': "tab", ' ': "", 'a': "", 'é': "", '😀': ""} {
		if got, ok := TextKey(r); got != want || ok != (want != "") {
			t.Errorf("TextKey(%q) = %q %t, want %q", r, got, ok, want)
		}
	}
}
