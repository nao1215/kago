package driver

import (
	"image"
	"reflect"
	"testing"
)

// TestDragPath moves in five equal steps that end at the drag's end, also
// backwards.
func TestDragPath(t *testing.T) {
	for _, c := range []struct {
		p    []int
		want []image.Point
	}{
		{[]int{0, 0, 100, 50}, []image.Point{{20, 10}, {40, 20}, {60, 30}, {80, 40}, {100, 50}}},
		{[]int{100, 50, 0, 0}, []image.Point{{80, 40}, {60, 30}, {40, 20}, {20, 10}, {0, 0}}},
		{[]int{7, 7, 9, 7}, []image.Point{{7, 7}, {7, 7}, {8, 7}, {8, 7}, {9, 7}}},
	} {
		if got := DragPath(c.p); !reflect.DeepEqual(got, c.want) {
			t.Errorf("DragPath(%v) = %v, want %v", c.p, got, c.want)
		}
	}
}
