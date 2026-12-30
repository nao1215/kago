package engine

import (
	"testing"

	"pgregory.net/rapid"
)

func TestPercentPair(t *testing.T) {
	for _, tc := range []struct {
		changed, limit float64
		want           string
	}{
		{98.811198, 0.05, "98.81 0.05"},
		{3, 0.1, "3 0.1"},
		{0.5, 0.001, "0.5 0.001"},
		{0.004, 0, "0.004 0"},
		{0.0000004, 0, "0.0000004 0"},
		{99.999, 50, "99.999 50"},
		{100, 0.05, "100 0.05"},
		{0.0501, 0.05, "0.0501 0.05"},
		{0.051, 0.05, "0.051 0.05"},
		{1.004, 1, "1.004 1"},
	} {
		changed, limit := percentPair(tc.changed, tc.limit)
		if got := changed + " " + limit; got != tc.want {
			t.Fatalf("%v %v: got %q want %q", tc.changed, tc.limit, got, tc.want)
		}
	}
}

func TestPercentPairProperties(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		changed := rapid.Float64Range(0, 100).Draw(t, "changed")
		limit := rapid.Float64Range(0, 100).Draw(t, "limit")
		c, l := percentPair(changed, limit)
		if changed > 0 && c == "0" || limit > 0 && l == "0" {
			t.Fatalf("non-zero printed as 0: %q %q", c, l)
		}
		if changed < 100 && c == "100" {
			t.Fatalf("%v printed as 100", changed)
		}
		if changed != limit && c == l && changed-limit > 1e-9 {
			t.Fatalf("%v and %v both read %q", changed, limit, c)
		}
	})
}

// TestPercentPrecision pins the decimals chosen at 0 and 100, which need no
// extra digits, and next to them, which do.
func TestPercentPrecision(t *testing.T) {
	for v, want := range map[float64]int{0: 2, 100: 2, 0.001: 3, 99.999: 3, 50: 2} {
		if got := percentPrecision(v); got != want {
			t.Errorf("percentPrecision(%v) = %d, want %d", v, got, want)
		}
	}
}
