package hygiene

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestThirdpartyMatrix(t *testing.T) {
	if issues := CheckThirdparty(os.DirFS(filepath.Join(repository(t), "e2e/thirdparty"))); len(issues) != 0 {
		t.Fatal(issues)
	}
}
func TestThirdpartyMatrixGuard(t *testing.T) {
	original := os.DirFS(filepath.Join(repository(t), "e2e/thirdparty"))
	for _, change := range []string{"input", "shot", "toolkit", "reason", "waiver", "mask"} {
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
					text = strings.ReplaceAll(text, "reason:", "explanation:")
				case "waiver":
					if path == "matrix.yaml" {
						text = strings.Replace(text, "status: required", "status: not applicable\n      reason: This cell is deliberately waived in the guard fixture.", 1)
					}
				case "mask":
					text = strings.ReplaceAll(text, "# Mask justification:", "# Hidden justification:")
				}
				fixture[path] = &fstest.MapFile{Data: []byte(text)}
			}
			if len(CheckThirdparty(fixture)) == 0 {
				t.Fatal("coverage violation accepted", change)
			}
		})
	}
}
