//go:build linux

package wayland

import (
	"fmt"
	"slices"
	"strings"
)

// Key codes here are Linux evdev codes: the virtual keyboard sends them, and
// the compositor adds 8 to reach the XKB keycode of its keymap.

// key is one press of a key code, with shift held when the character is the
// key's shifted level.
type key struct {
	code  uint32
	shift bool
}

const (
	evdevShift = 42
	// extraBase is the first evdev code kago assigns to characters the US
	// layout lacks. It lies past every code a keyboard sends, so it cannot
	// shadow a real key.
	extraBase = 0x300
	// maxExtra bounds the characters one session can type outside the
	// US layout; each takes one key code in the keymap.
	maxExtra = 512
)

// namedCodes maps every driver.NamedKeys name to its key.
var namedCodes = map[string]key{
	"ctrl": {code: 29}, "alt": {code: 56}, "shift": {code: evdevShift}, "super": {code: 125},
	"enter": {code: 28}, "tab": {code: 15}, "esc": {code: 1}, "space": {code: 57}, "backspace": {code: 14}, "delete": {code: 111}, "insert": {code: 110},
	"up": {code: 103}, "down": {code: 108}, "left": {code: 105}, "right": {code: 106}, "home": {code: 102}, "end": {code: 107}, "pageup": {code: 104}, "pagedown": {code: 109},
	"f1": {code: 59}, "f2": {code: 60}, "f3": {code: 61}, "f4": {code: 62}, "f5": {code: 63}, "f6": {code: 64}, "f7": {code: 65}, "f8": {code: 66}, "f9": {code: 67}, "f10": {code: 68}, "f11": {code: 87}, "f12": {code: 88},
	"minus": {code: 12}, "hyphen": {code: 12}, "plus": {code: 13, shift: true}, "comma": {code: 51}, "period": {code: 52}, "question": {code: 53, shift: true},
	"less": {code: 51, shift: true}, "greater": {code: 52, shift: true}, "bracketleft": {code: 26}, "bracketright": {code: 27},
}

// usRows lists the US layout's character keys by evdev code: the
// unshifted character, then the shifted one.
var usRows = []struct {
	first uint32
	plain string
	shift string
}{
	{2, "1234567890-=", "!@#$%^&*()_+"},
	{16, "qwertyuiop[]", "QWERTYUIOP{}"},
	{30, "asdfghjkl;'`", "ASDFGHJKL:\"~"},
	{43, "\\zxcvbnm,./", "|ZXCVBNM<>?"},
}

var usKeys = func() map[rune]key {
	keys := map[rune]key{' ': {code: 57}, '\n': {code: 28}, '\t': {code: 15}}
	for _, row := range usRows {
		shifted := []rune(row.shift)
		for i, r := range []rune(row.plain) {
			code := row.first + uint32(i)
			keys[r] = key{code: code}
			keys[shifted[i]] = key{code: code, shift: true}
		}
	}
	return keys
}()

// keymap is the keymap kago gives the virtual keyboard: the system's US
// layout, by reference to the compositor's XKB data, plus one key per
// character typed outside it. The compositor compiles it and sends clients
// the compiled result.
type keymap struct {
	extra []rune
}

// lookup returns the key for a named key or a single character, and
// whether the keymap had to grow to hold it.
func (m *keymap) lookup(name string) (key, bool, error) {
	if k, ok := namedCodes[strings.ToLower(name)]; ok {
		return k, false, nil
	}
	runes := []rune(name)
	if len(runes) != 1 {
		return key{}, false, fmt.Errorf("unknown key %q", name)
	}
	if k, ok := usKeys[runes[0]]; ok {
		return k, false, nil
	}
	if i := slices.Index(m.extra, runes[0]); i >= 0 {
		return key{code: extraBase + uint32(i)}, false, nil
	}
	if len(m.extra) >= maxExtra {
		return key{}, false, fmt.Errorf("more than %d distinct characters outside the US layout", maxExtra)
	}
	m.extra = append(m.extra, runes[0])
	// #nosec G115 -- extra holds at most maxExtra characters.
	return key{code: extraBase + uint32(len(m.extra)-1)}, true, nil
}

// text renders the keymap in the XKB text format.
func (m *keymap) text() string {
	var codes, symbols strings.Builder
	for i, r := range m.extra {
		code := extraBase + uint32(i) + 8
		fmt.Fprintf(&codes, "\t\t<KG%03d> = %d;\n", i, code)
		fmt.Fprintf(&symbols, "\t\tkey <KG%03d> { [ %s ] };\n", i, keysymName(r))
	}
	maximum := 255
	if len(m.extra) > 0 {
		maximum = extraBase + len(m.extra) - 1 + 8
	}
	return fmt.Sprintf(`xkb_keymap {
	xkb_keycodes "kago" {
		include "evdev"
		maximum = %d;
%s	};
	xkb_types "kago" { include "complete" };
	xkb_compat "kago" { include "complete" };
	xkb_symbols "kago" {
		include "pc+us+inet(evdev)"
%s	};
};
`, maximum, codes.String(), symbols.String())
}

// keysymName names r's keysym: XKB accepts U<hex> for any Unicode
// character.
func keysymName(r rune) string { return fmt.Sprintf("U%04X", r) }
