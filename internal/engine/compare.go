package engine

import (
	"strconv"
	"strings"
)

// maxDecimals covers the exact decimal expansion of any float64.
const maxDecimals = 1100

// percentText renders v with at most p decimals and no trailing zeros.
func percentText(v float64, p int) string {
	s := strconv.FormatFloat(v, 'f', p, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
	}
	return s
}

// percentPrecision is the fewest decimals, at least two, that keep a non-zero
// v from reading 0 and a v below 100 from reading 100.
func percentPrecision(v float64) int {
	p := 2
	for p < maxDecimals && (v > 0 && percentText(v, p) == "0" || v < 100 && percentText(v, p) == "100") {
		p++
	}
	return p
}

// percentPair renders the changed share and its limit compactly; when the two
// differ but would read alike, both get more decimals until they do not.
func percentPair(changed, limit float64) (string, string) {
	pc, pl := percentPrecision(changed), percentPrecision(limit)
	for changed != limit && percentText(changed, pc) == percentText(limit, pl) && pc < maxDecimals {
		pc++
		pl++
	}
	return percentText(changed, pc), percentText(limit, pl)
}
