//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
	"github.com/nao1215/kago/internal/driver"
)

var keyNames = map[string]uint32{"ctrl": 0xffe3, "control": 0xffe3, "shift": 0xffe1, "alt": 0xffe9, "super": 0xffeb, "escape": 0xff1b, "return": 0xff0d, "enter": 0xff0d, "tab": 0xff09, "backspace": 0xff08, "delete": 0xffff, "home": 0xff50, "end": 0xff57, "left": 0xff51, "up": 0xff52, "right": 0xff53, "down": 0xff54, "pageup": 0xff55, "pagedown": 0xff56, "space": 32, "question": 63, "period": 46, "comma": 44, "greater": 62, "less": 60, "bracketright": 93, "bracketleft": 91, "next": 0xff56, "prior": 0xff55, "plus": 43, "minus": 45}

// Input injects events into the private display.
func (s *session) Input(ctx context.Context, in driver.Input) (err error) {
	ctx, cancel := context.WithTimeout(ctx, driver.OperationTimeout(ctx))
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.prepareInput(ctx, in.Kind == "key" || in.Kind == "type"); err != nil {
		return err
	}
	var held []string
	defer func() {
		for i := len(held) - 1; i >= 0; i-- {
			err = errors.Join(err, s.key(held[i], false))
		}
	}()
	for _, mod := range in.Modifiers {
		if err := s.key(mod, true); err != nil {
			return err
		}
		held = append(held, mod)
	}
	switch in.Kind {
	case "key":
		return s.chord(in.Text)
	case "type":
		for _, r := range in.Text {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := s.typeRune(r); err != nil {
				return err
			}
		}
		return nil
	default:
		return s.pointer(ctx, in)
	}
}
func symbol(name string) (uint32, error) {
	if sym, ok := keyNames[strings.ToLower(name)]; ok {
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
	for i := 1; i <= 12; i++ {
		if strings.EqualFold(name, fmt.Sprintf("F%d", i)) {
			return uint32(0xffbd + i), nil
		}
	}
	return 0, fmt.Errorf("unknown key %q", name)
}
func (s *session) mapping(sym uint32) (xproto.Keycode, bool, error) {
	setup := xproto.Setup(s.conn)
	// #nosec G115 -- Values come from the X11 keycode range or validated client coordinates.
	count := byte(int(setup.MaxKeycode) - int(setup.MinKeycode) + 1)
	generation := s.keymapEpoch.Load()
	if s.keymap == nil || s.keymapGeneration != generation {
		mapping, err := xproto.GetKeyboardMapping(s.conn, setup.MinKeycode, count).Reply()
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
	return xtest.FakeInputChecked(s.conn, kind, byte(code), 0, s.root, 0, 0, 0).Check()
}
func (s *session) chord(text string) (err error) {
	parts := strings.Split(text, "+")
	if text == "+" {
		parts = []string{"plus"}
	}
	var pressed []string
	defer func() {
		for i := len(pressed) - 1; i >= 0; i-- {
			if releaseErr := s.key(pressed[i], false); err == nil {
				err = releaseErr
			}
		}
	}()
	for _, name := range parts {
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
func (s *session) button(ctx context.Context, button byte, down bool) error {
	kind := byte(xproto.ButtonRelease)
	if down {
		kind = xproto.ButtonPress
	}
	if err := xtest.FakeInputChecked(s.conn, kind, button, 0, s.root, 0, 0, 0).Check(); err != nil {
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
	case "move":
		return nil
	case "drag":
		if len(p) != 4 {
			return fmt.Errorf("drag needs four coordinates")
		}
		if err := s.button(ctx, 1, true); err != nil {
			return err
		}
		defer func() { err = errors.Join(err, s.button(ctx, 1, false)) }()
		for i := 1; i <= 5; i++ {
			if err := s.move(ctx, p[0]+(p[2]-p[0])*i/5, p[1]+(p[3]-p[1])*i/5); err != nil {
				return err
			}
		}
		return nil
	case "click", "wheel":
		return s.clicks(ctx, in)
	default:
		return fmt.Errorf("unknown input %q", in.Kind)
	}
}
func (s *session) clicks(ctx context.Context, in driver.Input) error {
	button, count := byte(1), 1
	switch in.Button {
	case "right":
		button = 3
	case "middle":
		button = 2
	}
	if in.Count > 0 {
		count = in.Count
	}
	switch in.Kind {
	case "wheel":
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
	for range count {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.button(ctx, button, true); err != nil {
			return err
		}
		if err := s.button(ctx, button, false); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) prepareInput(ctx context.Context, keyboard bool) error {
	ctx, cancel := context.WithTimeout(ctx, driver.OperationTimeout(ctx))
	defer cancel()
	for {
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

func (s *session) typeRune(r rune) error {
	sym, err := symbol(string(r))
	if err != nil {
		return err
	}
	if _, _, err := s.mapping(sym); err == nil {
		return s.chord(string(r))
	}
	code, err := s.unicodeKey(sym)
	if err != nil {
		return err
	}
	if err := xtest.FakeInputChecked(s.conn, xproto.KeyPress, byte(code), 0, s.root, 0, 0, 0).Check(); err != nil {
		return err
	}
	return xtest.FakeInputChecked(s.conn, xproto.KeyRelease, byte(code), 0, s.root, 0, 0, 0).Check()
}

func (s *session) unicodeKey(sym uint32) (xproto.Keycode, error) {
	if code := s.unicodeKeys[sym]; code != 0 {
		return code, nil
	}
	setup := xproto.Setup(s.conn)
	mapping, err := xproto.GetKeyboardMapping(s.conn, setup.MinKeycode, byte(setup.MaxKeycode-setup.MinKeycode+1)).Reply()
	if err != nil {
		return 0, err
	}
	code, err := unusedKey(mapping, setup.MinKeycode)
	if err != nil {
		return 0, err
	}
	replacement := make([]xproto.Keysym, mapping.KeysymsPerKeycode)
	for i := range replacement {
		replacement[i] = xproto.Keysym(sym)
	}
	if err := xproto.ChangeKeyboardMappingChecked(s.conn, 1, code, mapping.KeysymsPerKeycode, replacement).Check(); err != nil {
		return 0, err
	}
	if s.unicodeKeys == nil {
		s.unicodeKeys = map[uint32]xproto.Keycode{}
	}
	// Keep assignments for the private display lifetime: clients decode key events asynchronously.
	s.unicodeKeys[sym] = code
	s.keymap = nil
	return code, nil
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
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		pointer, err := query()
		if err != nil {
			return err
		}
		if pointer.SameScreen && pointer.RootX == x && pointer.RootY == y {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("pointer did not reach (%d,%d), remained at (%d,%d): %w", x, y, pointer.RootX, pointer.RootY, ctx.Err())
		case <-ticker.C:
		}
	}
}

func awaitButton(ctx context.Context, button byte, down bool, query func() (*xproto.QueryPointerReply, error)) error {
	mask := uint16(1) << (button + 7)
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		pointer, err := query()
		if err != nil {
			return err
		}
		if (pointer.Mask&mask != 0) == down {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("button %d down=%t was not acknowledged: %w", button, down, ctx.Err())
		case <-ticker.C:
		}
	}
}
