//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jezek/xgb/xproto"
	"github.com/nao1215/kago/internal/driver"
)

// keySymbols maps every driver.NamedKeys name to its X11 keysym.
var keySymbols = map[string]uint32{
	"ctrl": 0xffe3, "alt": 0xffe9, "shift": 0xffe1, "super": 0xffeb,
	"enter": 0xff0d, "tab": 0xff09, "esc": 0xff1b, "space": ' ', "backspace": 0xff08, "delete": 0xffff, "insert": 0xff63,
	"up": 0xff52, "down": 0xff54, "left": 0xff51, "right": 0xff53, "home": 0xff50, "end": 0xff57, "pageup": 0xff55, "pagedown": 0xff56,
	"f1": 0xffbe, "f2": 0xffbf, "f3": 0xffc0, "f4": 0xffc1, "f5": 0xffc2, "f6": 0xffc3, "f7": 0xffc4, "f8": 0xffc5, "f9": 0xffc6, "f10": 0xffc7, "f11": 0xffc8, "f12": 0xffc9,
	"minus": '-', "hyphen": '-', "plus": '+', "comma": ',', "period": '.', "question": '?', "less": '<', "greater": '>', "bracketleft": '[', "bracketright": ']',
}

// Input injects events into the private display.
func (s *session) Input(ctx context.Context, in driver.Input) (err error) {
	ctx, cancel := context.WithTimeout(ctx, driver.OperationTimeout(ctx))
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.prepareInput(ctx, in.Kind == driver.Key || in.Kind == driver.Type); err != nil {
		return err
	}
	var held []string
	defer func() {
		for i := len(held) - 1; i >= 0; i-- {
			err = errors.Join(err, s.key(held[i], false))
		}
	}()
	for _, mod := range in.Modifiers {
		if err := s.key(string(mod), true); err != nil {
			return err
		}
		held = append(held, string(mod))
	}
	switch in.Kind {
	case driver.Key:
		return s.chord(in.Text)
	case driver.Type:
		if err := s.premap(in.Text); err != nil {
			return err
		}
		for _, r := range in.Text {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := s.typeRune(ctx, r); err != nil {
				return err
			}
		}
		return nil
	default:
		return s.pointer(ctx, in)
	}
}
func symbol(name string) (uint32, error) {
	if sym, ok := keySymbols[strings.ToLower(name)]; ok {
		return sym, nil
	}
	if len([]rune(name)) == 1 {
		r := []rune(name)[0]
		if r == '\n' {
			return 0xff0d, nil
		}
		if r == '\t' {
			return 0xff09, nil
		}
		if r <= 255 {
			return uint32(r), nil
		}
		return uint32(r) | 0x01000000, nil
	}
	return 0, fmt.Errorf("unknown key %q", name)
}
func (s *session) mapping(sym uint32) (xproto.Keycode, bool, error) {
	setup := xproto.Setup(s.conn)
	generation := s.keymapEpoch.Load()
	if s.keymap == nil || s.keymapGeneration != generation {
		mapping, err := s.keyboardMapping()
		if err != nil {
			return 0, false, err
		}
		s.keymap = mapping
		s.keymapGeneration = generation
	}
	mapping := s.keymap
	for i, key := range mapping.Keysyms {
		column := i % int(mapping.KeysymsPerKeycode)
		if uint32(key) == sym && column < 2 {
			// #nosec G115 -- Values come from the X11 keycode range or validated client coordinates.
			return xproto.Keycode(int(setup.MinKeycode) + i/int(mapping.KeysymsPerKeycode)), column == 1, nil
		}
	}
	return 0, false, fmt.Errorf("key symbol U+%04X is absent from the X11 keymap", sym)
}
func (s *session) key(name string, down bool) error {
	sym, err := symbol(name)
	if err != nil {
		return err
	}
	code, _, err := s.mapping(sym)
	if err != nil {
		return err
	}
	kind := byte(xproto.KeyRelease)
	if down {
		kind = xproto.KeyPress
	}
	return s.fake(kind, byte(code), 0)
}

// chord presses the keys of a driver.ParseChord value.
func (s *session) chord(text string) error {
	keys, err := driver.ParseChord(text)
	if err != nil {
		return err
	}
	return s.press(keys)
}

// press holds keys down in order, adding shift for a key on the shifted
// level, and releases them in reverse.
func (s *session) press(keys []string) (err error) {
	var pressed []string
	defer func() {
		for i := len(pressed) - 1; i >= 0; i-- {
			if releaseErr := s.key(pressed[i], false); err == nil {
				err = releaseErr
			}
		}
	}()
	for _, name := range keys {
		sym, err := symbol(name)
		if err != nil {
			return err
		}
		_, shift, err := s.mapping(sym)
		if err != nil {
			return err
		}
		if shift {
			if err := s.key("shift", true); err != nil {
				return err
			}
			pressed = append(pressed, "shift")
		}
		if err := s.key(name, true); err != nil {
			return err
		}
		pressed = append(pressed, name)
	}
	return nil
}
func (s *session) move(ctx context.Context, x, y int) error {
	if s.explicitWindow {
		geometry, err := xproto.GetGeometry(s.conn, xproto.Drawable(s.window)).Reply()
		if err != nil {
			return err
		}
		if x < 0 || y < 0 || x >= int(geometry.Width) || y >= int(geometry.Height) {
			return fmt.Errorf("pointer (%d, %d) is outside selected client %dx%d", x, y, geometry.Width, geometry.Height)
		}
	}
	// #nosec G115 -- Values come from the X11 keycode range or validated client coordinates.
	translated, err := xproto.TranslateCoordinates(s.conn, s.window, s.root, int16(x), int16(y)).Reply()
	if err != nil {
		return err
	}
	if err := xproto.WarpPointerChecked(s.conn, 0, s.root, 0, 0, 0, 0, translated.DstX, translated.DstY).Check(); err != nil {
		return err
	}
	return awaitPointer(ctx, translated.DstX, translated.DstY, func() (*xproto.QueryPointerReply, error) { return xproto.QueryPointer(s.conn, s.root).Reply() })
}

// clickGap is the XTEST delay, in milliseconds, before each repeated press of
// a multi-click. Chromium counted presses delivered without a gap as separate
// single clicks, so a double-click only placed the caret; the gap stays far
// inside every toolkit's double-click interval.
const clickGap = 30

func (s *session) button(ctx context.Context, button byte, down bool, delay uint32) error {
	kind := byte(xproto.ButtonRelease)
	if down {
		kind = xproto.ButtonPress
	}
	if err := s.fake(kind, button, delay); err != nil {
		return err
	}
	// Scroll buttons can be synthesized as an atomic press/release pair.
	if button > 3 {
		return nil
	}
	return awaitButton(ctx, button, down, func() (*xproto.QueryPointerReply, error) { return xproto.QueryPointer(s.conn, s.root).Reply() })
}
func (s *session) pointer(ctx context.Context, in driver.Input) (err error) {
	p := in.Points
	if len(p) < 2 {
		return fmt.Errorf("pointer action needs coordinates")
	}
	if err := s.move(ctx, p[0], p[1]); err != nil {
		return err
	}
	switch in.Kind {
	case driver.Move:
		return nil
	case driver.Drag:
		if len(p) != 4 {
			return fmt.Errorf("drag needs four coordinates")
		}
		if err := s.button(ctx, 1, true, 0); err != nil {
			return err
		}
		defer func() { err = errors.Join(err, s.button(ctx, 1, false, 0)) }()
		for i := 1; i <= 5; i++ {
			if err := s.move(ctx, p[0]+(p[2]-p[0])*i/5, p[1]+(p[3]-p[1])*i/5); err != nil {
				return err
			}
		}
		return nil
	case driver.Click, driver.Wheel:
		return s.clicks(ctx, in)
	default:
		return fmt.Errorf("unknown input %q", in.Kind)
	}
}
func (s *session) clicks(ctx context.Context, in driver.Input) error {
	button, count := byte(1), 1
	switch in.Button {
	case driver.Right:
		button = 3
	case driver.Middle:
		button = 2
	}
	if in.Count > 0 {
		count = in.Count
	}
	switch in.Kind {
	case driver.Wheel:
		if len(in.Points) != 3 {
			return fmt.Errorf("wheel needs three values")
		}
		count = in.Points[2]
		button = 5
		if count < 0 {
			count = -count
			button = 4
		}
	}
	for i := range count {
		if err := ctx.Err(); err != nil {
			return err
		}
		var delay uint32
		if i > 0 && button <= 3 {
			delay = clickGap
		}
		if err := s.button(ctx, button, true, delay); err != nil {
			return err
		}
		if err := s.button(ctx, button, false, 0); err != nil {
			return err
		}
	}
	return nil
}

// prepareInput runs within the deadline Input sets.
func (s *session) prepareInput(ctx context.Context, keyboard bool) error {
	for {
		// A replacement subject can appear after the step selected its window.
		if err := s.awaitShown(ctx); err != nil {
			return err
		}
		if err := s.refreshTarget(ctx); err != nil {
			return err
		}
		if err := s.activate(ctx, keyboard); err == nil {
			return nil
		} else if !vanishedWindow(err) {
			return err
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("application focus did not settle after a window transition: %w", err)
		}
	}
}

func (s *session) typeRune(ctx context.Context, r rune) error {
	sym, err := symbol(string(r))
	if err != nil {
		return err
	}
	// Another client may have remapped a spare keycode since it was assigned.
	if epoch := s.keymapEpoch.Load(); epoch != s.unicodeEpoch {
		if _, err := s.retainUnicode(); err != nil {
			return err
		}
		s.unicodeEpoch = epoch
	}
	code, ok := s.unicode.lookup(sym)
	if !ok {
		if _, _, err := s.mapping(sym); err == nil {
			return s.press([]string{string(r)})
		}
		if code, err = s.unicodeKey(ctx, sym); err != nil {
			return err
		}
	}
	if err := s.fake(xproto.KeyPress, byte(code), 0); err != nil {
		return err
	}
	return s.fake(xproto.KeyRelease, byte(code), 0)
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
		if _, ok := s.unicode.codes[sym]; ok {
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
		if err != nil {
			// No unused keycode: the remaining characters are remapped while typing.
			return nil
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
	s.unicode.assign(sym, code)
	s.keymap = nil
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
	s.unicode.retain(func(code xproto.Keycode, held uint32) bool {
		offset := (int(code) - int(setup.MinKeycode)) * width
		return width > 0 && offset >= 0 && offset < len(mapping.Keysyms) && uint32(mapping.Keysyms[offset]) == held
	})
	return mapping, nil
}

func (s *session) reuseKey(ctx context.Context, sym uint32) (xproto.Keycode, error) {
	if code, ok := s.unicode.evict(); ok {
		return code, nil
	}
	if err := s.ping(ctx, s.window); err != nil {
		return 0, fmt.Errorf("no spare keycode for U+%04X: the client may still be decoding the %d remapped keycodes and %w; split the type step", sym&0xffffff, len(s.unicode.syms), err)
	}
	s.unicode.fence()
	if code, ok := s.unicode.evict(); ok {
		return code, nil
	}
	return 0, fmt.Errorf("private X11 keymap has no spare keycode for U+%04X", sym&0xffffff)
}

// answered drains the received _NET_WM_PING replies and reports whether one
// carried serial.
func (s *session) answered(serial uint32) bool {
	for {
		select {
		case answered := <-s.pongs:
			if answered == serial {
				return true
			}
		default:
			return false
		}
	}
}

// errNoPing reports a client that does not advertise _NET_WM_PING.
var errNoPing = errors.New("it does not support _NET_WM_PING")

// AwaitInputRead pings the selected client twice, or the subject when the
// selected client is gone, and waits for each answer. A toolkit answers while
// reading its events, so the first answer follows every input event delivered
// before the ping. GDK answers while it reads, before it handles the events
// read with the ping, and reads again only after handling them, so the second
// answer follows the handling of the input. A client without _NET_WM_PING (Xt
// applications such as xeyes) returns at once.
func (s *session) AwaitInputRead(ctx context.Context) error {
	for _, window := range []xproto.Window{s.window, s.subject} {
		err := s.ping(ctx, window)
		if err == nil {
			err = s.ping(ctx, window)
		}
		if err == nil || errors.Is(err, errNoPing) {
			return nil
		}
		if !vanishedWindow(err) {
			return fmt.Errorf("application did not read its input: client %d %w", window, err)
		}
	}
	return nil
}

// ActiveClient returns the window labwc reports in _NET_ACTIVE_WINDOW.
func (s *session) ActiveClient() uint64 {
	return uint64(s.propertyWindow(s.root, "_NET_ACTIVE_WINDOW"))
}

// ping sends _NET_WM_PING to window and waits for its reply. A client answers
// after reading every event queued before the ping.
func (s *session) ping(ctx context.Context, window xproto.Window) error {
	protocols, err := s.property(window, "WM_PROTOCOLS", xproto.AtomAtom, 64)
	if err != nil {
		return err
	}
	supported := false
	for _, protocol := range card32s(protocols.Value) {
		supported = supported || xproto.Atom(protocol) == s.netWmPing
	}
	if !supported {
		return errNoPing
	}
	s.pingSerial++
	serial := s.pingSerial
	event := xproto.ClientMessageEvent{Format: 32, Window: window, Type: s.wmProtocols, Data: xproto.ClientMessageDataUnionData32New([]uint32{uint32(s.netWmPing), serial, uint32(window), 0, 0})}
	if err := xproto.SendEventChecked(s.conn, false, window, xproto.EventMaskNoEvent, string(event.Bytes())).Check(); err != nil {
		return err
	}
	// A toolkit can drop the ping of a window it destroyed while reading the
	// events before it, so a vanished window ends the wait.
	return poll(ctx, windowPoll, func() (bool, error) {
		if s.answered(serial) {
			return true, nil
		}
		exists, _, err := s.windowState(window)
		if err == nil && !exists {
			err = xproto.WindowError{BadValue: uint32(window)}
		}
		return false, err
	}, func(err error) error { return fmt.Errorf("it did not answer _NET_WM_PING: %w", err) })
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
	return 0, fmt.Errorf("private X11 keymap has no unused keycode for another Unicode character")
}

func awaitPointer(ctx context.Context, x, y int16, query func() (*xproto.QueryPointerReply, error)) error {
	var pointer *xproto.QueryPointerReply
	return poll(ctx, inputPoll, func() (bool, error) {
		var err error
		pointer, err = query()
		return err == nil && pointer.SameScreen && pointer.RootX == x && pointer.RootY == y, err
	}, func(err error) error {
		return fmt.Errorf("pointer did not reach (%d,%d), remained at (%d,%d): %w", x, y, pointer.RootX, pointer.RootY, err)
	})
}

func awaitButton(ctx context.Context, button byte, down bool, query func() (*xproto.QueryPointerReply, error)) error {
	mask := uint16(1) << (button + 7)
	return poll(ctx, inputPoll, func() (bool, error) {
		pointer, err := query()
		return err == nil && (pointer.Mask&mask != 0) == down, err
	}, func(err error) error {
		return fmt.Errorf("button %d down=%t was not acknowledged: %w", button, down, err)
	})
}
