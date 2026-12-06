package driver

import "testing"

func TestCheckSize(t *testing.T) {
	for _, c := range []struct {
		width, height int
		ok            bool
	}{
		{1, 1, true}, {MaxSide, MaxPixels / MaxSide, true}, {0, 1, false}, {1, 0, false},
		{MaxSide + 1, 1, false}, {1, MaxSide + 1, false}, {MaxSide, MaxSide, false},
	} {
		if err := CheckSize(c.width, c.height); (err == nil) != c.ok {
			t.Errorf("CheckSize(%d, %d) = %v, want ok=%t", c.width, c.height, err, c.ok)
		}
	}
}

func TestInputKindPointer(t *testing.T) {
	for kind, pointer := range map[InputKind]bool{"": false, Key: false, Type: false, Click: true, Move: true, Drag: true, Wheel: true} {
		if kind.Pointer() != pointer {
			t.Errorf("%q.Pointer() = %t", kind, !pointer)
		}
	}
}
