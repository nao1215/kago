// Package report writes what a run leaves for its reader: report.json and
// report.html in the artifacts directory, and the himorime metrics file.
package report

import (
	"encoding/json"
	"html/template"
	"io"
	"path/filepath"

	"github.com/nao1215/kago/internal/fsutil"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

// Write writes deterministic JSON and an offline HTML trace.
func Write(dir string, results []result.Result) error {
	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	if err := fsutil.WriteBytes(filepath.Join(dir, "report.json"), data); err != nil {
		return err
	}
	page, err := template.New("trace").Funcs(template.FuncMap{"input": func(s spec.Step) (string, error) { data, err := json.Marshal(s); return string(data), err }}).Parse(reportTemplate)
	if err != nil {
		return err
	}
	return fsutil.WriteFile(filepath.Join(dir, "report.html"), func(w io.Writer) error { return page.Execute(w, results) })
}

const reportTemplate = `<!doctype html><html lang="en"><meta charset="utf-8"><title>kago trace</title><style>body{font:16px system-ui;margin:2rem;background:#15181c;color:#eee}article{border-top:1px solid #666;padding:1rem}img{max-width:240px}pre{white-space:pre-wrap}a{color:#8bcaff}.error{color:#ff9b9b}</style><h1>kago trace</h1>{{range .}}<section><h2>{{.Name}}</h2><p>{{.Spec}} · {{.Duration}}</p><p class="error">{{.Error}}</p>{{if .Forced}}<p class="error">Forced stop: {{.Forced}}</p>{{end}}{{if .RSSEnd}}<p>Final process-tree RSS: {{.RSSEnd}} bytes</p>{{end}}{{range .Steps}}<article><pre>{{input .Step}}</pre><p>{{.Reason}} · {{.Duration}}; input {{.InputDuration}}, wait {{.WaitDuration}}, capture {{.CaptureDuration}}</p>{{with .Measurement}}<p>Measured {{.Name}} sample {{.Sample}}: {{.Duration}} to observed completion; process-tree RSS {{.RSS}} bytes</p>{{end}}<p class="error">{{.Error}}</p>{{with .BeforeState}}<details><summary>Driver state before</summary><pre>{{.}}</pre></details>{{end}}{{with .AfterState}}<details><summary>Driver state after</summary><pre>{{.}}</pre></details>{{end}}{{if .Before}}<img alt="Before" src="{{.Before}}">{{end}}{{if .After}}<img alt="After" src="{{.After}}">{{end}}<p>{{if .DebugBefore}}<a href="{{.DebugBefore}}">Full before</a> {{end}}{{if .DebugAfter}}<a href="{{.DebugAfter}}">Full after</a> {{end}}{{if .Actual}}<a href="{{.Actual}}">Actual</a> {{end}}{{if .Reference}}<a href="{{.Reference}}">Reference</a> {{end}}{{if .Approved}}<a href="{{.Approved}}">Approved</a> {{end}}{{if .Flight}}<a href="{{.Flight}}">Flight recording</a> {{end}}{{if .Diff}}<a href="{{.Diff}}"><img alt="Difference" src="{{.Diff}}"></a>{{end}}</p></article>{{end}}</section>{{end}}</html>`
