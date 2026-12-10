package hygiene

import (
	"strings"
	"testing"
	"testing/fstest"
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
