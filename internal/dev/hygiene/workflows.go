package hygiene

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

// coverageWorkflows reads the workflows coverage.yml waits for and merges.
var coverageWorkflows = regexp.MustCompile(`for workflow in ([^;]+); do`)

// CheckGUIWorkflows reports a workflow under .github/workflows that runs
// kago against applications but leaves its coverage out of coverage.yml's
// number or has no weekly run to notice a changed runner image.
func CheckGUIWorkflows(fsys fs.FS) []string {
	const dir = ".github/workflows"
	coverage, err := fs.ReadFile(fsys, path.Join(dir, "coverage.yml"))
	if err != nil {
		return []string{"coverage.yml: " + err.Error()}
	}
	var merged []string
	if m := coverageWorkflows.FindSubmatch(coverage); m != nil {
		merged = strings.Fields(string(m[1]))
	}
	names, err := fs.Glob(fsys, path.Join(dir, "*.yml"))
	if err != nil {
		return []string{err.Error()}
	}
	var issues []string
	for _, name := range names {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			issues = append(issues, name+": "+err.Error())
			continue
		}
		text := string(data)
		if !strings.Contains(text, "kago run") && !strings.Contains(text, "kago snapshot update") {
			continue
		}
		base := path.Base(name)
		if !strings.Contains(text, "make build-cover") {
			issues = append(issues, base+": runs kago without make build-cover")
		}
		if !slices.Contains(merged, base) {
			issues = append(issues, base+": runs kago but coverage.yml does not merge its coverage")
		}
		if !strings.Contains(text, "schedule:") {
			issues = append(issues, base+": runs kago against applications without a schedule")
		}
	}
	return issues
}
