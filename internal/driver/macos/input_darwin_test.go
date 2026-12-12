//go:build darwin

package macos

import (
	"reflect"
	"testing"

	"github.com/nao1215/kago/internal/driver"
)

func TestChordEventsCarryTheHeldModifiers(t *testing.T) {
	events, err := chordEvents("ctrl-shift-n")
	if err != nil {
		t.Fatal(err)
	}
	want := []event{
		{Kind: "key", Code: 0x3B, Down: true, Flags: flagControl},
		{Kind: "key", Code: 0x38, Down: true, Flags: flagControl | flagShift},
		{Kind: "key", Code: 0x2D, Down: true, Flags: flagControl | flagShift},
		{Kind: "key", Code: 0x2D, Flags: flagControl | flagShift},
		{Kind: "key", Code: 0x38, Flags: flagControl},
		{Kind: "key", Code: 0x3B},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events %+v, want %+v", events, want)
	}
}

func TestChordEventsAddShiftForShiftedCharacters(t *testing.T) {
	for text, code := range map[string]uint16{"A": 0x00, "?": 0x2C, "question": 0x2C, "plus": 0x18} {
		events, err := chordEvents(text)
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != 4 || events[0].Code != 0x38 || events[1].Code != code || events[1].Flags != flagShift || events[3].Flags != 0 {
			t.Fatalf("%s: events %+v, want shift around key %#x", text, events, code)
		}
	}
}

func TestChordEventsTypeCharactersWithoutAKey(t *testing.T) {
	events, err := chordEvents("é")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Text != "é" || !events[0].Down || events[1].Text != "é" || events[1].Down {
		t.Fatalf("events %+v, want the text pressed and released", events)
	}
}

func TestChordEventsRejectUnknownKeys(t *testing.T) {
	if _, err := chordEvents("ctrl-nothing"); err == nil {
		t.Fatal("an unknown key was accepted")
	}
}

func TestTypeEvents(t *testing.T) {
	events := typeEvents("a😀\n\t")
	want := []event{
		{Kind: "key", Down: true, Text: "a"}, {Kind: "key", Text: "a"},
		{Kind: "key", Down: true, Text: "😀"}, {Kind: "key", Text: "😀"},
		{Kind: "key", Code: 0x24, Down: true}, {Kind: "key", Code: 0x24},
		{Kind: "key", Code: 0x30, Down: true}, {Kind: "key", Code: 0x30},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events %+v, want %+v", events, want)
	}
}

func TestHeldFlags(t *testing.T) {
	flags, codes, err := heldFlags([]driver.Modifier{driver.Ctrl, driver.Super})
	if err != nil || flags != flagControl|flagCommand || !reflect.DeepEqual(codes, []uint16{0x3B, 0x37}) {
		t.Fatalf("flags %#x codes %v: %v", flags, codes, err)
	}
	if _, _, err := heldFlags([]driver.Modifier{"meta"}); err == nil {
		t.Fatal("an unknown modifier was accepted")
	}
}
