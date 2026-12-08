//go:build linux

package main

import "testing"

// A compositor's keymap names keysyms or writes them as numbers; both read
// as the same keysyms, at the level shift selects.
func TestParseKeymapReadsNamesAndNumbers(t *testing.T) {
	const text = `xkb_keymap {
xkb_keycodes "test" {
	<AE01> = 10;
	<ESC> = 9;
	<FK13> = 191;
	<LatA> = 38;
	alias <AC01> = <LatA>;
};
xkb_symbols "test" {
	key <AE01> { [ 1, exclam ] };
	key <ESC> { [ 0xff1b ] };
	key <FK13> { type= "ONE_LEVEL", symbols[1]= [ U3042 ] };
	key <AC01> { [ 0x61, 0x41 ] };
};
};`
	keys, err := parseKeymap(text)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		code  uint32
		shift bool
		want  uint32
	}{{10, false, '1'}, {10, true, '!'}, {9, false, 0xff1b}, {191, false, 0x1003042}, {191, true, 0x1003042}, {38, true, 'A'}, {77, false, 0}} {
		if got := keys.keysym(tc.code, tc.shift); got != tc.want {
			t.Errorf("keycode %d shift=%t is %#x, want %#x", tc.code, tc.shift, got, tc.want)
		}
	}
	if r, ok := character(0x1003042); !ok || r != 'あ' {
		t.Errorf("the Unicode keysym types %q", r)
	}
	if _, ok := character(0xff1b); ok {
		t.Error("Escape types a character")
	}
}

// Every pixel of a grid window differs from every other, so a shifted,
// flipped or channel-swapped capture cannot match it.
func TestGridColorIsUniquePerPixel(t *testing.T) {
	seen := map[uint32]bool{}
	for y := range 600 {
		for x := range 700 {
			c := gridColor(x, y)
			if seen[c] {
				t.Fatalf("(%d, %d) repeats colour %#06x", x, y, c)
			}
			seen[c] = true
		}
	}
}
