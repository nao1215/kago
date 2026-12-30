package kit

import "slices"

// Stack returns target and then, bottom to top, the windows above it that
// cover it. windows lists the desktop's windows topmost first; same reports
// the entry of target in it, and covers reports a window shown over part of
// target. A target missing from windows has every window above it.
func Stack[W any](target W, windows []W, same, covers func(W) bool) []W {
	above := windows
	if i := slices.IndexFunc(windows, same); i >= 0 {
		above = windows[:i]
	}
	layers := []W{target}
	for _, w := range slices.Backward(above) {
		if covers(w) {
			layers = append(layers, w)
		}
	}
	return layers
}
