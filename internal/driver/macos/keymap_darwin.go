//go:build darwin

package macos

// Modifier flags of Quartz events.
const (
	flagShift   = 0x20000
	flagControl = 0x40000
	flagOption  = 0x80000
	flagCommand = 0x100000
)

// modifierKey is a modifier's virtual key code and the flag it sets.
type modifierKey struct {
	code uint16
	flag uint64
}

// modifierKeys maps the driver's modifier names: super is the command key.
var modifierKeys = map[string]modifierKey{
	"ctrl": {0x3B, flagControl}, "alt": {0x3A, flagOption}, "shift": {0x38, flagShift}, "super": {0x37, flagCommand},
}

// namedKeys maps the named keys of driver.NamedKeys that are not modifiers
// and not one character to virtual key codes. A Mac keyboard has help where
// a PC keyboard has insert, and its delete key is backspace; forward delete
// is delete.
var namedKeys = map[string]uint16{
	"enter": 0x24, "tab": 0x30, "esc": 0x35, "space": 0x31, "backspace": 0x33, "delete": 0x75, "insert": 0x72,
	"up": 0x7E, "down": 0x7D, "left": 0x7B, "right": 0x7C, "home": 0x73, "end": 0x77, "pageup": 0x74, "pagedown": 0x79,
	"f1": 0x7A, "f2": 0x78, "f3": 0x63, "f4": 0x76, "f5": 0x60, "f6": 0x61,
	"f7": 0x62, "f8": 0x64, "f9": 0x65, "f10": 0x6D, "f11": 0x67, "f12": 0x6F,
}

// namedCharacters maps the named keys that stand for one character.
var namedCharacters = map[string]rune{
	"minus": '-', "hyphen": '-', "plus": '+', "comma": ',', "period": '.', "question": '?',
	"less": '<', "greater": '>', "bracketleft": '[', "bracketright": ']',
}

// characterKey is the key that types a character on the US layout and
// whether it needs shift.
type characterKey struct {
	code  uint16
	shift bool
}

// usKeys maps the characters of the US (ANSI) layout to their keys. The
// layout is the default of a GitHub runner; a chord's letters keep their
// key positions on other layouts, as the shortcuts of applications do.
var usKeys = func() map[rune]characterKey {
	plain := map[rune]uint16{
		'a': 0x00, 's': 0x01, 'd': 0x02, 'f': 0x03, 'h': 0x04, 'g': 0x05, 'z': 0x06, 'x': 0x07, 'c': 0x08, 'v': 0x09,
		'b': 0x0B, 'q': 0x0C, 'w': 0x0D, 'e': 0x0E, 'r': 0x0F, 'y': 0x10, 't': 0x11, '1': 0x12, '2': 0x13, '3': 0x14,
		'4': 0x15, '6': 0x16, '5': 0x17, '=': 0x18, '9': 0x19, '7': 0x1A, '-': 0x1B, '8': 0x1C, '0': 0x1D, ']': 0x1E,
		'o': 0x1F, 'u': 0x20, '[': 0x21, 'i': 0x22, 'p': 0x23, 'l': 0x25, 'j': 0x26, '\'': 0x27, 'k': 0x28, ';': 0x29,
		'\\': 0x2A, ',': 0x2B, '/': 0x2C, 'n': 0x2D, 'm': 0x2E, '.': 0x2F, '`': 0x32, ' ': 0x31,
	}
	shifted := map[rune]rune{
		'~': '`', '!': '1', '@': '2', '#': '3', '$': '4', '%': '5', '^': '6', '&': '7', '*': '8', '(': '9', ')': '0',
		'_': '-', '+': '=', '{': '[', '}': ']', '|': '\\', ':': ';', '"': '\'', '<': ',', '>': '.', '?': '/',
	}
	keys := make(map[rune]characterKey, 2*len(plain))
	for r, code := range plain {
		keys[r] = characterKey{code: code}
		if r >= 'a' && r <= 'z' {
			keys[r-'a'+'A'] = characterKey{code: code, shift: true}
		}
	}
	for r, base := range shifted {
		keys[r] = characterKey{code: plain[base], shift: true}
	}
	return keys
}()
