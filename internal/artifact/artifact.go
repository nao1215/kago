// Package artifact names where kago keeps the files of a run: the approved
// images beside a spec, their copy in the artifacts directory, a scenario's
// trace directory and the traces of its earlier attempts, and which files
// are specs. The engine, which writes them, and the run, which checks them
// before any scenario starts, read the names here.
package artifact

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Screens is the directory of approved images beside a spec, and of their
// copy in the artifacts directory.
const Screens = "__screens__"

// SpecYAML is the usual suffix of a spec file.
const SpecYAML = ".kago.yaml"

// SpecYML is the other suffix of a spec file.
const SpecYML = ".kago.yml"

// ApplicationLog is the application's output in a scenario's trace directory.
const ApplicationLog = "application.log"

// IsSpec reports whether path names a spec file.
func IsSpec(path string) bool {
	return strings.HasSuffix(path, SpecYAML) || strings.HasSuffix(path, SpecYML)
}

// Layout returns, for one scenario, the directory of its approved images
// beside the spec, the copy of that directory in the artifacts directory,
// and its trace directory. The images of a platform, an app.size and a
// display scale, given as its suffix such as "@125", share a directory.
func Layout(specPath, artifacts, platform string, size []int, scale, scenario string) (approved, copied, trace string) {
	shots := filepath.Join(Screens, fmt.Sprintf("%s-%dx%d%s", platform, size[0], size[1], scale), scenario)
	return filepath.Join(filepath.Dir(specPath), shots), filepath.Join(artifacts, shots), filepath.Join(artifacts, scenario)
}

// Attempt is the trace directory an earlier attempt of scenario moves to.
func Attempt(scenario string, n int) string {
	return fmt.Sprintf("%s.attempt-%d", scenario, n)
}
