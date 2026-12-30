package hygiene

import (
	"io/fs"
	"path"
	"strings"
)

// inspectDrivers are the directories of the drivers whose Inspect fills
// the state of --debug-steps and of the flight recording, each followed by
// the directories of the code its Inspect shares.
var inspectDrivers = [][]string{
	{"internal/driver/linux", "internal/driver/internal/linuxhost"},
	{"internal/driver/wayland", "internal/driver/internal/linuxhost"},
	{"internal/driver/windows"},
	{"internal/driver/macos"},
}

// inspectKeys are the keys every driver's state holds, so a trace reads
// alike on every system.
var inspectKeys = []string{"application_log", "size", "subject_window", "window", "window_exists", "window_title", "input_focus", "active_window", "application_windows", "origin", "client_size", "pointer_root", "pointer_client", "captured_window", "capture_rule", "processes"}

// CheckInspectKeys reports each key of inspectKeys that a driver's
// production files never name as a string.
func CheckInspectKeys(fsys fs.FS) []string {
	var issues []string
	for _, dirs := range inspectDrivers {
		var source strings.Builder
		for _, dir := range dirs {
			issues = append(issues, readProduction(fsys, dir, &source)...)
		}
		for _, key := range inspectKeys {
			if !strings.Contains(source.String(), `"`+key+`"`) {
				issues = append(issues, dirs[0]+": the driver state lacks "+key)
			}
		}
	}
	return issues
}

// readProduction appends the non-test Go files of dir to source and
// returns the read failures.
func readProduction(fsys fs.FS, dir string, source *strings.Builder) []string {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return []string{dir + ": " + err.Error()}
	}
	var issues []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
			data, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
			if err != nil {
				issues = append(issues, err.Error())
				continue
			}
			source.Write(data)
		}
	}
	return issues
}
