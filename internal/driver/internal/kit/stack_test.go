package kit

import (
	"slices"
	"testing"
)

// TestStack returns the target first and then the covering windows above
// it from the bottom up, leaves out those below it and those that do not
// cover it, and takes every covering window as above a target the listing
// lacks.
func TestStack(t *testing.T) {
	type window struct {
		id     int
		covers bool
	}
	windows := []window{{1, true}, {2, false}, {3, true}, {4, true}, {5, true}}
	stack := func(target window) []int {
		var ids []int
		for _, w := range Stack(target, windows, func(w window) bool { return w.id == target.id }, func(w window) bool { return w.covers }) {
			ids = append(ids, w.id)
		}
		return ids
	}
	for target, want := range map[int][]int{4: {4, 3, 1}, 1: {1}, 5: {5, 4, 3, 1}, 9: {9, 5, 4, 3, 1}} {
		if got := stack(window{id: target}); !slices.Equal(got, want) {
			t.Errorf("target %d: %v, want %v", target, got, want)
		}
	}
}
