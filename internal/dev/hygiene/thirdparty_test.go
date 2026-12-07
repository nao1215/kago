package hygiene

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func TestThirdpartyMatrix(t *testing.T) {
	if issues := CheckThirdparty(os.DirFS(filepath.Join(repository(t), "e2e/thirdparty"))); len(issues) != 0 {
		t.Fatal(issues)
	}
}

var shortReason = regexp.MustCompile(`(?m)^(      )reason: .*\n(?:        .*\n)*`)

func TestThirdpartyMatrixGuard(t *testing.T) {
	original := os.DirFS(filepath.Join(repository(t), "e2e/thirdparty"))
	for _, change := range []string{"input", "shot", "toolkit", "reason", "waiver", "mask", "delay"} {
		t.Run(change, func(t *testing.T) {
			fixture := fstest.MapFS{}
			paths, err := fs.Glob(original, "*")
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range paths {
				if !strings.HasSuffix(path, ".yaml") {
					continue
				}
				data, err := fs.ReadFile(original, path)
				if err != nil {
					t.Fatal(err)
				}
				text := string(data)
				switch change {
				case "input":
					text = strings.ReplaceAll(text, "日本語", "ASCII")
				case "shot":
					text = strings.ReplaceAll(text, "feature-dialog-closed", "ordinary-checkpoint")
				case "toolkit":
					text = strings.ReplaceAll(text, "# Toolkit: Tk", "# Toolkit: Unknown")
				case "reason":
					// Shorten every multi-line applicability reason below the minimum length.
					text = shortReason.ReplaceAllString(text, "${1}reason: too short\n")
				case "waiver":
					if path == "matrix.yaml" {
						text = strings.Replace(text, "status: required", "status: not applicable\n      reason: This cell is deliberately waived in the guard fixture.", 1)
					}
				case "mask":
					text = strings.ReplaceAll(text, "# Mask justification:", "# Hidden justification:")
				case "delay":
					// A fixed delay before the animation checkpoint replaces the condition wait.
					text = strings.ReplaceAll(text, "  - shot: feature-animation", "  - wait:\n      delay: 1s\n  - shot: feature-animation")
				}
				fixture[path] = &fstest.MapFile{Data: []byte(text)}
			}
			issues := CheckThirdparty(fixture)
			if len(issues) == 0 {
				t.Fatal("coverage violation accepted", change)
			}
			if change == "delay" && !strings.Contains(strings.Join(issues, "\n"), "animation/GTK4: no input/checkpoint coverage") {
				t.Fatal("an animation checkpoint after a fixed delay was accepted", issues)
			}
			if change == "reason" && !strings.Contains(strings.Join(issues, "\n"), "missing applicability reason") {
				t.Fatal("short reason was not reported by the length rule", issues)
			}
		})
	}
}
