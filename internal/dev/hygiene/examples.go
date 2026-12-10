package hygiene

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/spec"
)

// exampleDocuments are the hand-written documents whose yaml blocks K037
// verifies: a Markdown file, or a directory searched for *.md at any depth.
var exampleDocuments = []string{
	"README.md",
	"website/content",
	"skills",
}

// exampleMarker is the comment on the line directly above a yaml block that
// says how the block is verified.
var exampleMarker = regexp.MustCompile(`^<!-- verify: (spec|spec invalid|part|none:(.*)) -->$`)

// exampleDisplays are the displays a spec example must load for, as kago run
// evaluates its coordinates for the display it drives.
var exampleDisplays = []driver.Display{driver.DisplayX11, driver.DisplayWayland, driver.DisplayWindows, driver.DisplayMacOS}

// examplePart is the spec a part example completes: a top-level steps key
// replaces the scenario's steps, an app mapping is merged key by key into
// this app, and every other key replaces this one's. The scenario holds one
// shot because a scenario without steps does not load, and the window is
// large enough for the positions the documents click.
func examplePart() (top, app map[string]any, steps any) {
	top = map[string]any{"version": "1"}
	app = map[string]any{"command": "kago-doc-example", "size": []any{1280, 800}}
	return top, app, []any{map[string]any{"shot": "example"}}
}

// docExample is one yaml block of a document.
type docExample struct {
	// line is the line of the opening fence.
	line int
	// marker is the comment above the fence, "" when there is none.
	marker string
	// body is the block's text without the fences.
	body string
}

// CheckDocExamples verifies every yaml block of the documents under roots
// by the marker above it, and reports a block without a known marker.
func CheckDocExamples(fsys fs.FS, roots []string) []string {
	var issues []string
	for _, root := range roots {
		err := fs.WalkDir(fsys, root, func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || path.Ext(name) != ".md" {
				return err
			}
			data, err := fs.ReadFile(fsys, name)
			if err != nil {
				return err
			}
			for _, example := range docExamples(string(data)) {
				if err := example.verify(); err != nil {
					issues = append(issues, fmt.Sprintf("%s:%d: %v", name, example.line, err))
				}
			}
			return nil
		})
		if err != nil {
			issues = append(issues, err.Error())
		}
	}
	return issues
}

// docExamples returns the fenced yaml blocks of a Markdown document. A block
// fenced by another language is skipped whole, so yaml inside it is not read.
func docExamples(text string) []docExample {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var examples []docExample
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimLeft(lines[i], " ")
		fence := len(trimmed) - len(strings.TrimLeft(trimmed, "`"))
		if fence < 3 {
			continue
		}
		indent := len(lines[i]) - len(trimmed)
		info := strings.TrimSpace(trimmed[fence:])
		end := i + 1
		var body []string
		for ; end < len(lines); end++ {
			closing := strings.TrimSpace(lines[end])
			if strings.HasPrefix(closing, strings.Repeat("`", fence)) && strings.Trim(closing, "`") == "" {
				break
			}
			body = append(body, strings.TrimPrefix(lines[end], strings.Repeat(" ", indent)))
		}
		if info == "yaml" || info == "yml" {
			marker := ""
			if i > 0 {
				marker = strings.TrimSpace(lines[i-1])
			}
			examples = append(examples, docExample{line: i + 1, marker: marker, body: strings.Join(body, "\n") + "\n"})
		}
		i = end
	}
	return examples
}

// verify applies the block's marker.
func (e docExample) verify() error {
	m := exampleMarker.FindStringSubmatch(e.marker)
	switch {
	case m == nil:
		return errors.New("yaml block without a verify marker on the line above; write <!-- verify: spec -->, <!-- verify: spec invalid -->, <!-- verify: part --> or <!-- verify: none: REASON -->")
	case m[1] == "spec":
		return loadExample(e.body)
	case m[1] == "spec invalid":
		if loadExample(e.body) == nil {
			return errors.New("verify: spec invalid, but the spec loads")
		}
		return nil
	case m[1] == "part":
		data, err := completePart(e.body)
		if err == nil {
			err = loadExample(data)
		}
		return err
	case strings.TrimSpace(m[2]) == "":
		return errors.New("verify: none needs a reason after the colon")
	}
	return nil
}

// completePart returns the spec examplePart completed by the part in body.
func completePart(body string) (string, error) {
	var part map[string]any
	if err := yaml.Unmarshal([]byte(body), &part); err != nil {
		return "", fmt.Errorf("a part must be a YAML mapping: %w", err)
	}
	full, app, steps := examplePart()
	for key, value := range part {
		switch key {
		case "steps":
			steps = value
		case "app":
			fields, ok := value.(map[string]any)
			if !ok {
				return "", errors.New("app of a part must be a mapping")
			}
			maps.Copy(app, fields)
		default:
			full[key] = value
		}
	}
	full["app"] = app
	full["scenarios"] = []any{map[string]any{"name": "example", "steps": steps}}
	data, err := yaml.Marshal(full)
	return string(data), err
}

// loadExample loads body as a spec file the way kago run does before it
// launches anything: parsed, its fixture sources found, its coordinates
// evaluated for every display and its environment references set.
func loadExample(body string) (err error) {
	dir, err := os.MkdirTemp("", "kago-doc-example-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	file := filepath.Join(dir, "example.kago.yaml")
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		return err
	}
	for _, display := range exampleDisplays {
		suite, _, err := spec.LoadLines(file, display)
		if err != nil {
			return fmt.Errorf("does not load on %s: %s", display, strings.ReplaceAll(err.Error(), file, "example"))
		}
		for _, scenario := range suite.Scenarios {
			if err := suite.CheckEnvironment(scenario); err != nil {
				return fmt.Errorf("scenario %s: %w", scenario.Name, err)
			}
		}
	}
	return nil
}
