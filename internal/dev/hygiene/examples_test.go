package hygiene

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nao1215/kago/internal/cli"
)

func TestDocExamples(t *testing.T) { rule(t, "K037") }

// docWith is a document holding one yaml block under marker.
func docWith(marker, body string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("# Title\n\n" + marker + "\n```yaml\n" + body + "```\n")}
}

func TestDocExamplesGuard(t *testing.T) {
	const full = "version: \"1\"\napp:\n  command: viewer\n  size: [640, 480]\nscenarios:\n  - name: open\n    steps:\n      - shot: start\n"
	accepted := map[string]*fstest.MapFile{
		"spec":                docWith("<!-- verify: spec -->", full),
		"spec invalid":        docWith("<!-- verify: spec invalid -->", "version: \"1\"\nscenarios: []\n"),
		"part steps":          docWith("<!-- verify: part -->", "steps:\n  - key: enter\n  - shot: after\n"),
		"part app":            docWith("<!-- verify: part -->", "app:\n  idle:\n    file: busy\n"),
		"part settling":       docWith("<!-- verify: part -->", "settling:\n  masks: [[0, 0, 200, 30]]\n"),
		"none":                docWith("<!-- verify: none: a GitHub Actions workflow -->", "on: push\n"),
		"other language":      {Data: []byte("```sh\nkago run\n```\n")},
		"yaml in other fence": {Data: []byte("````markdown\n```yaml\nnot: [checked\n```\n````\n")},
	}
	for name, doc := range accepted {
		if issues := CheckDocExamples(fstest.MapFS{"docs/page.md": doc}, []string{"docs"}); len(issues) != 0 {
			t.Errorf("%s: rejected %v", name, issues)
		}
	}
	rejected := map[string]struct {
		doc  *fstest.MapFile
		want string
	}{
		"no marker":           {&fstest.MapFile{Data: []byte("text\n\n```yaml\n" + full + "```\n")}, "page.md:3: yaml block without a verify marker"},
		"marker not adjacent": {&fstest.MapFile{Data: []byte("<!-- verify: spec -->\n\n```yaml\n" + full + "```\n")}, "without a verify marker"},
		"unknown marker":      {docWith("<!-- verify: sometimes -->", full), "without a verify marker"},
		"spec fails":          {docWith("<!-- verify: spec -->", strings.Replace(full, "shot: start", "shot: bad name", 1)), "page.md:4: does not load"},
		"invalid loads":       {docWith("<!-- verify: spec invalid -->", full), "but the spec loads"},
		"part fails":          {docWith("<!-- verify: part -->", "steps:\n  - click: [5000, 10]\n"), "does not load"},
		"part not a mapping":  {docWith("<!-- verify: part -->", "- key: enter\n"), "a part must be a YAML mapping"},
		"display missing":     {docWith("<!-- verify: part -->", "vars:\n  top: {x11: 36, wayland: 0, windows: 0}\nsteps:\n  - click: [10, \"${top}\"]\n"), "does not load on macos"},
		"none without reason": {docWith("<!-- verify: none: -->", "on: push\n"), "needs a reason"},
	}
	for name, c := range rejected {
		issues := CheckDocExamples(fstest.MapFS{"docs/page.md": c.doc}, []string{"docs"})
		if len(issues) != 1 || !strings.Contains(issues[0], c.want) {
			t.Errorf("%s: want one issue containing %q, got %v", name, c.want, issues)
		}
	}
}

// TestSkillCommands runs every kago command of the agent skill, which coding
// agents copy verbatim, in an empty directory: a renamed subcommand or flag
// fails with KGO3001 there, while a run that finds no spec files is fine.
// An output the page shows must be what the command prints.
func TestSkillCommands(t *testing.T) {
	pages, err := filepath.Glob(filepath.Join(repository(t), "skills", "kago", "*.md"))
	if err == nil {
		var refs []string
		refs, err = filepath.Glob(filepath.Join(repository(t), "skills", "kago", "references", "*.md"))
		pages = append(pages, refs...)
	}
	if err != nil || len(pages) < 2 {
		t.Fatalf("skill pages: %v %v", pages, err)
	}
	texts := map[string]string{}
	for _, page := range pages {
		// #nosec G304 -- The glob enumerates the repository's skill pages.
		data, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		texts[page] = string(data)
	}
	t.Chdir(t.TempDir())
	commands, outputs := 0, 0
	for _, page := range pages {
		for _, c := range SkillCommands(texts[page]) {
			if c.Args == nil {
				t.Errorf("%s:%d: an output block without a kago command before it", page, c.Line)
				continue
			}
			var out, stderr bytes.Buffer
			code := cli.Run(context.Background(), c.Args, &out, &stderr)
			if strings.HasPrefix(stderr.String(), "KGO3001") || code == 5 {
				t.Errorf("%s:%d: kago %s: exit %d: %s", page, c.Line, strings.Join(c.Args, " "), code, stderr.String())
			}
			if c.Output != "" {
				outputs++
				if strings.TrimSpace(out.String()) != c.Output {
					t.Errorf("%s:%d: kago %s prints\n%s\nnot what the page shows", page, c.Line, strings.Join(c.Args, " "), out.String())
				}
			}
			commands++
		}
	}
	if commands == 0 || outputs == 0 {
		t.Fatalf("found %d commands and %d outputs; the parser or the pages are wrong", commands, outputs)
	}
}

func TestSkillCommandsGuard(t *testing.T) {
	page := strings.Join([]string{
		"Run `kago fmt --resolved` first.", // 1
		"",
		"```shell", // 3
		"kago run a.kago.yaml # comment",
		"kago explain KGO2002",
		"```",
		"<!-- verify: output -->",
		"```text", // 8
		"shown",
		"```",
		"<!-- verify: output -->",
		"```text", // 12: follows no command
		"orphan",
		"```",
		"  ```shell", // 15: indented
		"  kago version",
		"  ```",
	}, "\n")
	want := []SkillCommand{
		{Line: 3, Args: []string{"run", "a.kago.yaml"}},
		{Line: 3, Args: []string{"explain", "KGO2002"}, Output: "shown"},
		{Line: 12, Output: "orphan"},
		{Line: 15, Args: []string{"version"}},
		{Line: 1, Args: []string{"fmt", "--resolved"}},
	}
	if got := SkillCommands(page); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands %+v, want %+v", got, want)
	}
}
