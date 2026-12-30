package kit

// TextKey returns the named key a desktop driver types for r: a line break
// (\n or \r) is the enter key and a tab the tab key. ok is false for every
// other character, which the driver types as text, so the keyboard layout
// does not matter.
func TextKey(r rune) (name string, ok bool) {
	switch r {
	case '\n', '\r':
		return "enter", true
	case '\t':
		return "tab", true
	}
	return "", false
}
