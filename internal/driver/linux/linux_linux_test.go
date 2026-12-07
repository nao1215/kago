//go:build linux

package linux

import (
	"testing"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

func TestCard32s(t *testing.T) {
	value := make([]byte, 9)
	xgb.Put32(value, 7)
	xgb.Put32(value[4:], 0xffffffff)
	if got := card32s(value); len(got) != 2 || got[0] != 7 || got[1] != 0xffffffff {
		t.Fatalf("card32s = %v", got)
	}
	if got := card32s(nil); len(got) != 0 {
		t.Fatalf("card32s(nil) = %v", got)
	}
}

func TestBorderChanged(t *testing.T) {
	borders := map[xproto.Window]uint16{}
	if borderChanged(borders, 7, 1) {
		t.Fatal("first configure of an unknown window reported a change")
	}
	if borderChanged(borders, 7, 1) {
		t.Fatal("unchanged border reported a change")
	}
	if !borderChanged(borders, 7, 0) {
		t.Fatal("removed border not reported")
	}
	if borderChanged(borders, 7, 0) {
		t.Fatal("removal reported twice")
	}
	borders[8] = 1
	if !borderChanged(borders, 8, 0) {
		t.Fatal("border recorded at creation not compared")
	}
}
