//go:build linux

package x11

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/driver/internal/kit"
)

// keySymbols maps every driver.NamedKeys name to its X11 keysym.
var keySymbols = map[string]uint32{
	"ctrl": 0xffe3, "alt": 0xffe9, "shift": 0xffe1, "super": 0xffeb,
	"enter": 0xff0d, "tab": 0xff09, "esc": 0xff1b, "space": ' ', "backspace": 0xff08, "delete": 0xffff, "insert": 0xff63,
	"up": 0xff52, "down": 0xff54, "left": 0xff51, "right": 0xff53, "home": 0xff50, "end": 0xff57, "pageup": 0xff55, "pagedown": 0xff56,
	"f1": 0xffbe, "f2": 0xffbf, "f3": 0xffc0, "f4": 0xffc1, "f5": 0xffc2, "f6": 0xffc3, "f7": 0xffc4, "f8": 0xffc5, "f9": 0xffc6, "f10": 0xffc7, "f11": 0xffc8, "f12": 0xffc9,
	"minus": '-', "hyphen": '-', "plus": '+', "comma": ',', "period": '.', "question": '?', "less": '<', "greater": '>', "bracketleft": '[', "bracketright": ']',
}

func symbol(name string) (uint32, error) {
	if sym, ok := keySymbols[strings.ToLower(name)]; ok {
		return sym, nil
	}
	if len([]rune(name)) == 1 {
		r := []rune(name)[0]
		// A line break or a tab in text is its key, as on every display.
		if key, ok := kit.TextKey(r); ok {
			return keySymbols[key], nil
		}
		if r <= 255 {
			return uint32(r), nil
		}
		return uint32(r) | 0x01000000, nil
	}
	return 0, fmt.Errorf("unknown key %q", name)
}

// keyboard holds the keymap kago last read and the keycodes it remapped to
// characters. Only step operations use it, except epoch, which the event
// goroutine advances on every MappingNotify.
type keyboard struct {
	epoch atomic.Uint64
	// keymap is the mapping read at epoch generation.
	keymap     *xproto.GetKeyboardMappingReply
	generation uint64
	unicode    keyPool
	// unicodeEpoch is the epoch at which unicode was last retained.
	unicodeEpoch uint64
}

func (s *session) mapping(sym uint32) (xproto.Keycode, bool, error) {
	setup := xproto.Setup(s.conn)
	generation := s.keyboard.epoch.Load()
	if s.keyboard.keymap == nil || s.keyboard.generation != generation {
		mapping, err := s.keyboardMapping()
		if err != nil {
			return 0, false, err
		}
		s.keyboard.keymap = mapping
		s.keyboard.generation = generation
	}
	mapping := s.keyboard.keymap
	for i, key := range mapping.Keysyms {
		column := i % int(mapping.KeysymsPerKeycode)
		if uint32(key) == sym && column < 2 {
			// #nosec G115 -- Values come from the X11 keycode range or validated client coordinates.
			return xproto.Keycode(int(setup.MinKeycode) + i/int(mapping.KeysymsPerKeycode)), column == 1, nil
		}
	}
	return 0, false, fmt.Errorf("key symbol U+%04X is absent from the X11 keymap", sym)
}

// keyPool tracks spare keycodes remapped to characters the keymap lacks. A
// client decodes a key event with the mapping current when it reads the event,
// so a keycode is only reused after a fence proves the client has read every
// event sent with its previous character.
type keyPool struct {
	codes  map[uint32]xproto.Keycode
	syms   map[xproto.Keycode]uint32
	used   map[xproto.Keycode]uint64
	tick   uint64
	fenced uint64
}

// lookup returns the keycode holding sym and records its use.
func (p *keyPool) lookup(sym uint32) (xproto.Keycode, bool) {
	code, ok := p.codes[sym]
	if ok {
		p.tick++
		p.used[code] = p.tick
	}
	return code, ok
}

// assign records that code now holds sym and is in use.
func (p *keyPool) assign(sym uint32, code xproto.Keycode) {
	if p.codes == nil {
		p.codes, p.syms, p.used = map[uint32]xproto.Keycode{}, map[xproto.Keycode]uint32{}, map[xproto.Keycode]uint64{}
	}
	p.codes[sym], p.syms[code] = code, sym
	p.tick++
	p.used[code] = p.tick
}

// evict frees the least recently used keycode whose last use precedes the
// latest fence.
func (p *keyPool) evict() (xproto.Keycode, bool) {
	var oldest xproto.Keycode
	found := false
	for code, used := range p.used {
		if used <= p.fenced && (!found || used < p.used[oldest]) {
			oldest, found = code, true
		}
	}
	if found {
		p.remove(oldest)
	}
	return oldest, found
}

// fence marks every use so far as read by the client.
func (p *keyPool) fence() { p.fenced = p.tick }

// retain drops assignments for which keep reports false, such as keycodes
// another client remapped.
func (p *keyPool) retain(keep func(xproto.Keycode, uint32) bool) {
	for code, sym := range p.syms {
		if !keep(code, sym) {
			p.remove(code)
		}
	}
}

func (p *keyPool) remove(code xproto.Keycode) {
	delete(p.codes, p.syms[code])
	delete(p.syms, code)
	delete(p.used, code)
}

// unicodeKey maps sym to a spare keycode, reusing one only after the client
// answered a _NET_WM_PING sent after the keycode's last use.
func (s *session) unicodeKey(ctx context.Context, sym uint32) (xproto.Keycode, error) {
	mapping, err := s.retainUnicode()
	if err != nil {
		return 0, err
	}
	code, err := unusedKey(mapping, xproto.Setup(s.conn).MinKeycode)
	if err != nil {
		code, err = s.reuseKey(ctx, sym)
		if err != nil {
			return 0, err
		}
	}
	return code, s.assignKey(mapping, sym, code)
}

// premap gives every character of text that the keymap lacks a spare keycode
// before the first key event, as long as unused keycodes last. A client can
// drop a key whose event arrives while it handles the keymap change made for
// it (Tk lost the second of three remapped characters), so a typed string
// changes the keymap between its key events only when it has more distinct
// missing characters than spare keycodes.
func (s *session) premap(text string) error {
	for _, r := range text {
		sym, err := symbol(string(r))
		if err != nil {
			return err
		}
		if _, ok := s.keyboard.unicode.codes[sym]; ok {
			continue
		}
		if _, _, err := s.mapping(sym); err == nil {
			continue
		}
		mapping, err := s.retainUnicode()
		if err != nil {
			return err
		}
		code, err := unusedKey(mapping, xproto.Setup(s.conn).MinKeycode)
		if errors.Is(err, errNoUnusedKey) {
			// The remaining characters are remapped while typing.
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.assignKey(mapping, sym, code); err != nil {
			return err
		}
	}
	return nil
}

// assignKey maps every column of code to sym and records it in the pool.
func (s *session) assignKey(mapping *xproto.GetKeyboardMappingReply, sym uint32, code xproto.Keycode) error {
	replacement := make([]xproto.Keysym, mapping.KeysymsPerKeycode)
	for i := range replacement {
		replacement[i] = xproto.Keysym(sym)
	}
	if err := xproto.ChangeKeyboardMappingChecked(s.conn, 1, code, mapping.KeysymsPerKeycode, replacement).Check(); err != nil {
		return err
	}
	s.keyboard.unicode.assign(sym, code)
	s.keyboard.keymap = nil
	return nil
}

// keyboardMapping reads the keysyms of every keycode from the server.
func (s *session) keyboardMapping() (*xproto.GetKeyboardMappingReply, error) {
	setup := xproto.Setup(s.conn)
	// #nosec G115 -- MinKeycode is at least 8, so the count of keycodes fits a byte.
	count := byte(int(setup.MaxKeycode) - int(setup.MinKeycode) + 1)
	return xproto.GetKeyboardMapping(s.conn, setup.MinKeycode, count).Reply()
}

// retainUnicode reads the server keymap and drops spare-keycode assignments it no longer holds.
func (s *session) retainUnicode() (*xproto.GetKeyboardMappingReply, error) {
	setup := xproto.Setup(s.conn)
	mapping, err := s.keyboardMapping()
	if err != nil {
		return nil, err
	}
	width := int(mapping.KeysymsPerKeycode)
	s.keyboard.unicode.retain(func(code xproto.Keycode, held uint32) bool {
		offset := (int(code) - int(setup.MinKeycode)) * width
		return width > 0 && offset >= 0 && offset < len(mapping.Keysyms) && uint32(mapping.Keysyms[offset]) == held
	})
	return mapping, nil
}

func (s *session) reuseKey(ctx context.Context, sym uint32) (xproto.Keycode, error) {
	if code, ok := s.keyboard.unicode.evict(); ok {
		return code, nil
	}
	// The keycodes are recycled only after the client that received the
	// typed keys, which can be another process than the selected client,
	// proved it read them.
	if err := s.fence(ctx); err != nil {
		return 0, fmt.Errorf("no spare keycode for U+%04X: the client may still be decoding the %d remapped keycodes and %w; split the type step", sym&0xffffff, len(s.keyboard.unicode.syms), err)
	}
	s.keyboard.unicode.fence()
	if code, ok := s.keyboard.unicode.evict(); ok {
		return code, nil
	}
	return 0, fmt.Errorf("private X11 keymap has no spare keycode for U+%04X", sym&0xffffff)
}

func unusedKey(mapping *xproto.GetKeyboardMappingReply, first xproto.Keycode) (xproto.Keycode, error) {
	width := int(mapping.KeysymsPerKeycode)
	if width == 0 {
		return 0, fmt.Errorf("empty X11 keymap")
	}
	for offset := len(mapping.Keysyms) - width; offset >= 0; offset -= width {
		empty := true
		for _, sym := range mapping.Keysyms[offset : offset+width] {
			empty = empty && sym == 0
		}
		if empty {
			// #nosec G115 -- The index is bounded by the server keymap keycode range.
			return first + xproto.Keycode(offset/width), nil
		}
	}
	return 0, errNoUnusedKey
}

// errNoUnusedKey reports a keymap whose every keycode holds a keysym.
var errNoUnusedKey = errors.New("private X11 keymap has no unused keycode for another Unicode character")
