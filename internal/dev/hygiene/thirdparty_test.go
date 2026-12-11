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
	// want names the issue a change must produce, where one message identifies it.
	want := map[string]string{
		"delay":     "animation/GTK4: no input/checkpoint coverage",
		"reason":    "missing applicability reason",
		"header":    "code.kago.yaml: missing Install header",
		"ownership": "code.kago.yaml: missing failure ownership",
		"isolation": "code.kago.yaml: unisolated HOME",
		"locale":    "code.kago.yaml: missing locale or theme",
		"version":   "unsupported matrix version",
		"duplicate": "duplicate toolkit Tk",
		"row":       "missing matrix row ascii",
		"status":    "ascii/GTK4: missing or invalid cell",
		"spec":      "code.kago.yaml",
		"matrix":    "unknown field",
		"repeat":    "iced.kago.yaml: iced-child-process app repeats the suite's Cwd",
		"repeatEnv": "iced.kago.yaml: iced-child-process app repeats the suite's env LANG",
	}
	for _, change := range []string{"input", "shot", "toolkit", "reason", "waiver", "mask", "delay", "header", "ownership", "isolation", "locale", "version", "duplicate", "row", "status", "spec", "matrix", "repeat", "repeatEnv"} {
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
				text = changeThirdpartyFile(change, path, text)
				fixture[path] = &fstest.MapFile{Data: []byte(text)}
			}
			issues := CheckThirdparty(fixture)
			if len(issues) == 0 {
				t.Fatal("coverage violation accepted", change)
			}
			if w, ok := want[change]; ok && !strings.Contains(strings.Join(issues, "\n"), w) {
				t.Fatalf("%s: %q not reported in %q", change, w, issues)
			}
		})
	}
}

// iceChild is the command line of iced's child-process scenario app.
const iceChild = "    command: /usr/bin/python3 fixtures/launch.py --child -- ../../bin/thirdparty/rust/release/kago-iced-example\n"

// changeThirdpartyFile breaks one header, environment entry or matrix field of
// the code or iced spec or the matrix for the guard case change.
func changeThirdpartyFile(change, path, text string) string {
	edits := map[string]map[string][2]string{
		"code.kago.yaml": {
			"header":    {"# Install: ", "# Installed "},
			"ownership": {"nothing is reported upstream", "nothing is said"},
			"isolation": {"HOME: '${workdir}/home'", "HOME: '/tmp/home'"},
			"locale":    {"LANG: C.UTF-8", "LANG: en_US.UTF-8"},
			"spec":      {"version: '1'", "version: '9'"},
		},
		"iced.kago.yaml": {
			// A scenario app copying the suite's values instead of inheriting them.
			"repeat":    {iceChild, iceChild + "    cwd: ${specdir}\n"},
			"repeatEnv": {iceChild, iceChild + "    env:\n      LANG: C.UTF-8\n"},
		},
		"matrix.yaml": {
			"version":   {"version: 1", "version: 2"},
			"duplicate": {"- Tk\n", "- Tk\n- Tk\n"},
			"row":       {"  ascii:", "  unknown-row:"},
			"status":    {"status: required", "status: maybe"},
			"matrix":    {"version: 1", "version: 1\nextra: true"},
		},
	}
	if edit, ok := edits[path][change]; ok {
		return strings.Replace(text, edit[0], edit[1], 1)
	}
	return text
}

func TestThirdpartyMatrixMissing(t *testing.T) {
	if issues := CheckThirdparty(fstest.MapFS{}); len(issues) != 1 || !strings.Contains(issues[0], "matrix.yaml") {
		t.Fatalf("missing matrix not reported alone: %q", issues)
	}
}
