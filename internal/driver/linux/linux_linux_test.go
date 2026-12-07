//go:build linux

package linux

import (
	"testing"

	"github.com/jezek/xgb"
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
