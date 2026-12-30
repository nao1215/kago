//go:build linux

package wayland

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nao1215/kago/internal/driver/internal/kit"
)

// Key codes here are Linux evdev codes: the virtual keyboard sends them, and
// the compositor adds 8 to reach the XKB keycode of its keymap.

// key is one press of a key code, with shift held when the character is the
// key's shifted level.
type key struct {
	code  uint32
	shift bool
}

// evdevShift is the left shift key.
const evdevShift = 42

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
	keys := map[rune]key{' ': {code: 57}}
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

// spareFirst is the evdev code of F13. kago lends F13 to F24, which the US
// layout leaves unbound on most keyboards and no spec can press, to the
// characters typed outside the US layout. Their XKB names are FK13 to FK24.
const spareFirst = 183

// spareKeys is how many keys kago lends at once.
const spareKeys = 12

// errSparesTaken reports that every spare key holds a character still in
// use; the caller fences the input sent so far and calls release.
var errSparesTaken = errors.New("every spare key holds a character")

// Modifier masks of the real modifiers in the US keymap: Shift, Control,
// Mod1 (Alt) and Mod4 (Super).
var modifierMasks = map[uint32]uint32{evdevShift: 1 << 0, 29: 1 << 2, 56: 1 << 3, 125: 1 << 6}

// keymap is the keymap kago gives the virtual keyboard: the system's US
// layout, by reference to the compositor's XKB data, with the spare keys
// rebound to characters typed outside it. The compositor compiles it and
// sends clients the compiled result.
type keymap struct {
	spares [spareKeys]rune
}

// lookup returns the key for a named key or a single character, and
// whether the keymap changed to hold it. With every spare key taken it
// returns errSparesTaken.
func (m *keymap) lookup(name string) (key, bool, error) {
	if k, ok := namedCodes[strings.ToLower(name)]; ok {
		return k, false, nil
	}
	runes := []rune(name)
	if len(runes) != 1 {
		return key{}, false, fmt.Errorf("unknown key %q", name)
	}
	// A line break or a tab in text is its key, as on every display.
	if name, ok := kit.TextKey(runes[0]); ok {
		return namedCodes[name], false, nil
	}
	if k, ok := usKeys[runes[0]]; ok {
		return k, false, nil
	}
	if i := slices.Index(m.spares[:], runes[0]); i >= 0 {
		return spare(i), false, nil
	}
	i := slices.Index(m.spares[:], 0)
	if i < 0 {
		return key{}, false, errSparesTaken
	}
	m.spares[i] = runes[0]
	return spare(i), true, nil
}

// shifted reports whether name is a named key or a character on the US
// layout's shifted level, such as question or "?": its press needs shift
// held, or the client reads the unshifted character of the same key.
func shifted(name string) bool {
	if k, ok := namedCodes[strings.ToLower(name)]; ok {
		return k.shift
	}
	runes := []rune(name)
	return len(runes) == 1 && usKeys[runes[0]].shift
}

// release frees every spare key. The caller has fenced the input sent with
// the current bindings, so no client still decodes an event with them.
func (m *keymap) release() { m.spares = [spareKeys]rune{} }

// errChordTooWide reports a chord that needs more characters outside the
// layout than the keymap has spare keys.
var errChordTooWide = errors.New("a chord holds more characters outside the US layout than kago has spare keys")

// withChord returns a copy of the keymap that binds every key of names
// outside the layout, and whether that copy differs from m. When the spare
// keys cannot hold the chord beside those already lent, it calls free, which
// waits until the application read the input sent so far, and binds the
// chord into freed spare keys, from its first key. A chord that needs more
// spare keys than there are fails with errChordTooWide. m itself does not
// change, so a failure leaves the keymap the compositor holds.
func (m keymap) withChord(names []string, free func() error) (keymap, bool, error) {
	next := m
	changed, err := next.bindAll(names)
	if errors.Is(err, errSparesTaken) {
		if err := free(); err != nil {
			return m, false, err
		}
		next.release()
		if _, err = next.bindAll(names); errors.Is(err, errSparesTaken) {
			return m, false, errChordTooWide
		}
		changed = true
	}
	if err != nil {
		return m, false, err
	}
	return next, changed, nil
}

// bindAll binds every key of names that is outside the layout, and reports
// whether the keymap changed. It returns errSparesTaken when the spare keys
// cannot hold them all.
func (m *keymap) bindAll(names []string) (bool, error) {
	changed := false
	for _, name := range names {
		_, grew, err := m.lookup(name)
		if err != nil {
			return changed, err
		}
		changed = changed || grew
	}
	return changed, nil
}

func spare(i int) key {
	// #nosec G115 -- i indexes spares, so it is below spareKeys.
	return key{code: spareFirst + uint32(i)}
}

// text renders the keymap in the XKB text format.
func (m *keymap) text() string {
	var symbols strings.Builder
	for i, r := range m.spares {
		if r != 0 {
			fmt.Fprintf(&symbols, "\t\toverride key <FK%d> { [ %s ] };\n", 13+i, keysymName(r))
		}
	}
	return fmt.Sprintf(`xkb_keymap {
	xkb_keycodes "kago" { include "evdev" };
	xkb_types "kago" { include "complete" };
	xkb_compat "kago" { include "complete" };
	xkb_symbols "kago" {
		include "pc+us+inet(evdev)"
%s	};
};
`, symbols.String())
}

// keysymName names r's keysym: XKB accepts U<hex> for any Unicode
// character.
func keysymName(r rune) string { return fmt.Sprintf("U%04X", r) }
