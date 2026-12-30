package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"path/filepath"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

func (e *execution) thumbnail(index int, phase string, img *image.RGBA) (string, error) {
	width := 240
	height := max(1, img.Rect.Dy()*width/img.Rect.Dx())
	thumb := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		srcY := img.Rect.Min.Y + y*img.Rect.Dy()/height
		for x := range width {
			srcX := img.Rect.Min.X + x*img.Rect.Dx()/width
			thumb.SetRGBA(x, y, img.RGBAAt(srcX, srcY))
		}
	}
	name := fmt.Sprintf("%03d-%s.jpg", index+1, phase)
	err := writeFile(filepath.Join(e.artifacts, name), func(w io.Writer) error {
		return jpeg.Encode(w, thumb, &jpeg.Options{Quality: 75})
	})
	return filepath.Join(e.scenario.Name, name), unsaved(err)
}

// WriteReport writes deterministic JSON and an offline HTML trace.
func WriteReport(dir string, results []result.Result) error {
	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	if err := writeBytes(filepath.Join(dir, "report.json"), data); err != nil {
		return err
	}
	page, err := template.New("trace").Funcs(template.FuncMap{"input": func(s spec.Step) (string, error) { data, err := json.Marshal(s); return string(data), err }}).Parse(reportTemplate)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "report.html"), func(w io.Writer) error { return page.Execute(w, results) })
}

const reportTemplate = `<!doctype html><html lang="en"><meta charset="utf-8"><title>kago trace</title><style>body{font:16px system-ui;margin:2rem;background:#15181c;color:#eee}article{border-top:1px solid #666;padding:1rem}img{max-width:240px}pre{white-space:pre-wrap}a{color:#8bcaff}.error{color:#ff9b9b}</style><h1>kago trace</h1>{{range .}}<section><h2>{{.Name}}</h2><p>{{.Spec}} · {{.Duration}}</p><p class="error">{{.Error}}</p>{{if .Forced}}<p class="error">Forced stop: {{.Forced}}</p>{{end}}{{if .RSSEnd}}<p>Final process-tree RSS: {{.RSSEnd}} bytes</p>{{end}}{{range .Steps}}<article><pre>{{input .Step}}</pre><p>{{.Reason}} · {{.Duration}}; input {{.InputDuration}}, wait {{.WaitDuration}}, capture {{.CaptureDuration}}</p>{{with .Measurement}}<p>Measured {{.Name}} sample {{.Sample}}: {{.Duration}} to observed completion; process-tree RSS {{.RSS}} bytes</p>{{end}}<p class="error">{{.Error}}</p>{{with .BeforeState}}<details><summary>Driver state before</summary><pre>{{.}}</pre></details>{{end}}{{with .AfterState}}<details><summary>Driver state after</summary><pre>{{.}}</pre></details>{{end}}{{if .Before}}<img alt="Before" src="{{.Before}}">{{end}}{{if .After}}<img alt="After" src="{{.After}}">{{end}}<p>{{if .DebugBefore}}<a href="{{.DebugBefore}}">Full before</a> {{end}}{{if .DebugAfter}}<a href="{{.DebugAfter}}">Full after</a> {{end}}{{if .Actual}}<a href="{{.Actual}}">Actual</a> {{end}}{{if .Approved}}<a href="{{.Approved}}">Approved</a> {{end}}{{if .Flight}}<a href="{{.Flight}}">Flight recording</a> {{end}}{{if .Diff}}<a href="{{.Diff}}"><img alt="Difference" src="{{.Diff}}"></a>{{end}}</p></article>{{end}}</section>{{end}}</html>`

// writeFlight writes the flight recording from from on, the start of the
// step before, next to the report when the step failed or --debug-steps
// asked for every step, with the driver's state, which holds the
// application's and the display server's output.
func (e *execution) writeFlight(ctx context.Context, index int, from time.Time, t *result.Trace) error {
	if t.Error == "" && !e.options.DebugSteps {
		return nil
	}
	name := fmt.Sprintf("%03d-flight", index+1)
	dir := filepath.Join(e.artifacts, name)
	if err := e.recording.Write(dir, from); err != nil {
		return unsaved(err)
	}
	state, err := e.device.Inspect(driver.WithoutWindowWait(ctx))
	if err != nil {
		// A driver whose display ended returns what it still knows.
		if state == nil {
			state = map[string]any{}
		}
		state["inspect_error"] = err.Error()
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := writeBytes(filepath.Join(dir, "state.json"), data); err != nil {
		return unsaved(err)
	}
	t.Flight = filepath.Join(e.scenario.Name, name, "index.html")
	return nil
}

// traceFrame records the frame before or after a step. It does not wait for
// the selected window: a step can hide it, as a key that opens a wizard in
// place of the main window, and the trace then has no frame for that phase.
func (e *execution) traceFrame(ctx context.Context, index int, phase string, t *result.Trace) error {
	start := time.Now()
	defer func() { t.CaptureDuration += time.Since(start) }()
	frame, err := e.device.Capture(driver.WithoutWindowWait(ctx))
	if err != nil {
		e.recording.lastShot = frameStamp{}
		if errors.Is(err, driver.ErrWindowUnavailable) {
			return nil
		}
		return err
	}
	name, err := e.thumbnail(index, phase, frame)
	if err != nil {
		return err
	}
	if phase == "before" {
		t.Before = name
	} else {
		t.After = name
	}
	if !e.options.DebugSteps {
		return nil
	}
	name = fmt.Sprintf("%03d-%s.png", index+1, phase)
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := writeFile(filepath.Join(e.artifacts, name), func(w io.Writer) error { return encoder.Encode(w, frame) }); err != nil {
		return unsaved(err)
	}
	debug := filepath.Join(e.scenario.Name, name)
	state, err := e.device.Inspect(ctx)
	if err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := writeBytes(filepath.Join(e.artifacts, fmt.Sprintf("%03d-%s-state.json", index+1, phase)), data); err != nil {
		return unsaved(err)
	}
	if phase == "before" {
		t.DebugBefore = debug
		t.BeforeState = state
	} else {
		t.DebugAfter = debug
		t.AfterState = state
	}
	return nil
}
