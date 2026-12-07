package engine

import (
	"encoding/json"
	"fmt"
	"html/template"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"

	"github.com/nao1215/kago/internal/spec"
)

func (e *execution) thumbnail(index int, phase string, img *image.RGBA) (string, error) {
	width := 240
	height := max(1, img.Rect.Dy()*width/img.Rect.Dx())
	thumb := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			thumb.Set(x, y, img.At(img.Rect.Min.X+x*img.Rect.Dx()/width, img.Rect.Min.Y+y*img.Rect.Dy()/height))
		}
	}
	name := fmt.Sprintf("%03d-%s.jpg", index+1, phase)
	err := writeFile(filepath.Join(e.artifacts, name), func(w io.Writer) error {
		return jpeg.Encode(w, thumb, &jpeg.Options{Quality: 75})
	})
	return filepath.Join(e.scenario.Name, name), err
}

// WriteReport writes deterministic JSON and an offline HTML trace.
func WriteReport(dir string, results []Result) error {
	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	if err := writeBytes(filepath.Join(dir, "report.json"), data); err != nil {
		return err
	}
	page, err := template.New("trace").Funcs(template.FuncMap{"input": func(s spec.Step) string { data, _ := json.Marshal(s); return string(data) }}).Parse(reportTemplate)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "report.html"), func(w io.Writer) error { return page.Execute(w, results) })
}

// writeFile atomically replaces path with the private file write produces, creating parent directories.
func writeFile(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".kago-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = write(f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// writeBytes atomically replaces path with data.
func writeBytes(path string, data []byte) error {
	return writeFile(path, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

const reportTemplate = `<!doctype html><html lang="en"><meta charset="utf-8"><title>kago trace</title><style>body{font:16px system-ui;margin:2rem;background:#15181c;color:#eee}article{border-top:1px solid #666;padding:1rem}img{max-width:240px}pre{white-space:pre-wrap}a{color:#8bcaff}.error{color:#ff9b9b}</style><h1>kago trace</h1>{{range .}}<section><h2>{{.Name}}</h2><p>{{.Spec}} · {{.Duration}}</p><p class="error">{{.Error}}</p>{{if .Forced}}<p class="error">Forced stop: {{.Forced}}</p>{{end}}{{if .RSSEnd}}<p>Final process-tree RSS: {{.RSSEnd}} bytes</p>{{end}}{{range .Steps}}<article><pre>{{input .Step}}</pre><p>{{.Reason}} · {{.Duration}}; input {{.InputDuration}}, wait {{.WaitDuration}}, capture {{.CaptureDuration}}</p>{{with .Measurement}}<p>Measured {{.Name}} sample {{.Sample}}: {{.Duration}} to observed completion; process-tree RSS {{.RSS}} bytes</p>{{end}}<p class="error">{{.Error}}</p>{{with .BeforeState}}<details><summary>Driver state before</summary><pre>{{.}}</pre></details>{{end}}{{with .AfterState}}<details><summary>Driver state after</summary><pre>{{.}}</pre></details>{{end}}{{if .Before}}<img alt="Before" src="{{.Before}}">{{end}}{{if .After}}<img alt="After" src="{{.After}}">{{end}}<p>{{if .DebugBefore}}<a href="{{.DebugBefore}}">Full before</a> {{end}}{{if .DebugAfter}}<a href="{{.DebugAfter}}">Full after</a> {{end}}{{if .Actual}}<a href="{{.Actual}}">Actual</a> {{end}}{{if .Approved}}<a href="{{.Approved}}">Approved</a> {{end}}{{if .Diff}}<a href="{{.Diff}}"><img alt="Difference" src="{{.Diff}}"></a>{{end}}</p></article>{{end}}</section>{{end}}</html>`
