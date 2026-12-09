package process

import "strings"

// Environment returns base with overrides applied: an overridden variable
// keeps only its new value. Names compare as the system compares them, so on
// Windows an override of PATH replaces Path.
func Environment(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		replaced := false
		for name := range overrides {
			replaced = replaced || sameVariable(name, key)
		}
		if !replaced {
			out = append(out, entry)
		}
	}
	for key, value := range overrides {
		out = append(out, key+"="+value)
	}
	return out
}
