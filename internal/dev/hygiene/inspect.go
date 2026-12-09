package hygiene

import (
	"io/fs"
	"path"
	"strings"
)

// inspectDrivers are the directories of the drivers whose Inspect fills
// the state of --debug-steps and of the flight recording.
var inspectDrivers = []string{"internal/driver/linux", "internal/driver/wayland", "internal/driver/windows", "internal/driver/macos"}

// inspectKeys are the keys every driver's state holds, so a trace reads
// alike on every system.
var inspectKeys = []string{"application_log", "size", "subject_window", "window", "window_exists", "window_title", "input_focus", "active_window", "application_windows", "origin", "client_size", "pointer_root", "pointer_client", "captured_window", "capture_rule", "processes"}

// CheckInspectKeys reports each key of inspectKeys that a driver's
// production files never name as a string.
func CheckInspectKeys(fsys fs.FS) []string {
	var issues []string
	for _, dir := range inspectDrivers {
		entries, err := fs.ReadDir(fsys, dir)
		if err != nil {
			issues = append(issues, dir+": "+err.Error())
			continue
		}
		var source strings.Builder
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
		for _, key := range inspectKeys {
			if !strings.Contains(source.String(), `"`+key+`"`) {
				issues = append(issues, dir+": the driver state lacks "+key)
			}
		}
	}
	return issues
}
