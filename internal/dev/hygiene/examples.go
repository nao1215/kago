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

// docExample is one fenced block of a document.
type docExample struct {
	// line is the line of the opening fence.
	line int
	// info is the fence's info string, such as yaml or shell.
	info string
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
				if example.info != "yaml" && example.info != "yml" {
					continue
				}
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

// docExamples returns the fenced blocks of a Markdown document with their
// info strings, indented ones and longer fences included. A block is read
// whole, so a fence inside it does not start another.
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
		marker := ""
		if i > 0 {
			marker = strings.TrimSpace(lines[i-1])
		}
		examples = append(examples, docExample{line: i + 1, info: info, marker: marker, body: strings.Join(body, "\n") + "\n"})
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

// SkillCommand is a kago command a page of the agent skill shows.
type SkillCommand struct {
	// Line is the line of the command, or of the shell block that holds it.
	Line int
	// Args are the command's arguments after kago.
	Args []string
	// Output is the text a <!-- verify: output --> block after the
	// command's shell block says it prints, "" when none does.
	Output string
}

// skillInline matches a `kago ...` code span in running text.
var skillInline = regexp.MustCompile("`(kago [^`]+)`")

// SkillCommands returns the kago commands of a page of the agent skill:
// every kago line of a shell block, with the output a verify: output text
// block right after the block gives its last command, and every inline
// `kago ...` span outside the blocks. An output block that follows no
// command comes back as a command without Args.
func SkillCommands(text string) []SkillCommand {
	var commands []SkillCommand
	last := -1
	for _, block := range docExamples(text) {
		switch {
		case block.info == "shell":
			last = -1
			for line := range strings.SplitSeq(block.body, "\n") {
				line, _, _ = strings.Cut(line, " #")
				if fields := strings.Fields(line); len(fields) > 0 && fields[0] == "kago" {
					commands = append(commands, SkillCommand{Line: block.line, Args: fields[1:]})
					last = len(commands) - 1
				}
			}
		case block.info == "text" && block.marker == "<!-- verify: output -->":
			// An output block with no command before it comes back without Args.
			if last < 0 {
				commands = append(commands, SkillCommand{Line: block.line})
			}
			commands[len(commands)-1].Output = strings.TrimSpace(block.body)
			last = -1
		default:
			last = -1
		}
	}
	for i, line := range strings.Split(outsideFences(text), "\n") {
		for _, m := range skillInline.FindAllStringSubmatch(line, -1) {
			commands = append(commands, SkillCommand{Line: i + 1, Args: strings.Fields(m[1])[1:]})
		}
	}
	return commands
}

// outsideFences returns text with the lines of its fenced blocks blanked,
// so line numbers stay.
func outsideFences(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for _, block := range docExamples(text) {
		end := block.line + strings.Count(block.body, "\n")
		for i := block.line - 1; i <= end && i < len(lines); i++ {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}
