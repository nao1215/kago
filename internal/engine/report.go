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
func WriteReport(dir string, results []Result) error {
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

// Result records one scenario's execution and classification.
type Result struct {
	// RSSEnd records process-tree resident bytes before cleanup.
	RSSEnd *uint64 `json:"rss_end_bytes,omitempty"`
	// Name identifies the scenario.
	Name string `json:"name"`
	// Spec identifies its source.
	Spec string `json:"spec"`
	// Steps contains the ordered trace.
	Steps []Trace `json:"steps"`
	// Error is empty on success.
	Error string `json:"error,omitempty"`
	// Code identifies the diagnostic of the scenario's primary failure.
	Code string `json:"code,omitempty"`
	// EarlierCodes maps earlier attempt numbers to their reported diagnostics.
	EarlierCodes map[int]string `json:"earlier_codes,omitempty"`
	// Execution distinguishes infrastructure errors from assertion failures.
	Execution bool `json:"execution_error,omitempty"`
	// Output marks an execution error of kago writing a screenshot or other
	// artifact, KGO5001, rather than of the application or display.
	Output bool `json:"output_error,omitempty"`
	// Duration measures the complete scenario in nanoseconds.
	Duration time.Duration `json:"duration_ns"`
	// Forced says how kago had to signal an application that did not exit when asked.
	Forced string `json:"forced_stop,omitempty"`
	// Attempts counts the runs of the scenario: more than 1 after
	// --retry-failed ran it again or with --repeat.
	Attempts int `json:"attempts,omitempty"`
	// Passes counts the runs that passed.
	Passes int `json:"passes,omitempty"`
	// Flaky reports a scenario that failed in some runs and passed in others.
	Flaky bool `json:"flaky,omitempty"`
	// EarlierRuns locates the trace directories of the runs before the
	// reported one, the last, relative to the artifacts directory.
	EarlierRuns []string `json:"earlier_runs,omitempty"`
	// SnapshotsUpdated counts the approved images kago snapshot update wrote.
	SnapshotsUpdated int `json:"snapshots_updated,omitempty"`
}

// Trace captures input, waiting and visual evidence for one step.
type Trace struct {
	// Measurement records a successful measured input before trace rendering.
	Measurement *Measurement `json:"measurement,omitempty"`
	// InputDuration measures driver input delivery separately from waiting.
	InputDuration time.Duration `json:"input_duration_ns,omitempty"`
	// WaitDuration measures the wait after an input operation.
	WaitDuration time.Duration `json:"wait_duration_ns,omitempty"`
	// CaptureDuration measures frame capture and trace image generation.
	CaptureDuration time.Duration `json:"capture_duration_ns,omitempty"`
	// DebugBefore locates the full frame preceding the action.
	DebugBefore string `json:"debug_before,omitempty"`
	// DebugAfter locates the full frame following the action.
	DebugAfter string `json:"debug_after,omitempty"`
	// BeforeState records optional driver state preceding the action.
	BeforeState map[string]any `json:"before_state,omitempty"`
	// AfterState records optional driver state following the action.
	AfterState map[string]any `json:"after_state,omitempty"`
	// Step is the authored action.
	Step spec.Step `json:"step"`
	// Reason identifies the wait contract.
	Reason string `json:"wait_reason,omitempty"`
	// Duration measures execution in nanoseconds.
	Duration time.Duration `json:"duration_ns"`
	// Before locates the preceding thumbnail.
	Before string `json:"before,omitempty"`
	// After locates the resulting thumbnail.
	After string `json:"after,omitempty"`
	// Actual locates a retained captured PNG.
	Actual string `json:"actual,omitempty"`
	// Approved locates a copy of the approved PNG on failure.
	Approved string `json:"approved,omitempty"`
	// Diff locates a magenta difference PNG.
	Diff string `json:"diff,omitempty"`
	// ChangedPercent is the changed share of unmasked pixels of a shot that exceeded its threshold.
	ChangedPercent *float64 `json:"changed_percent,omitempty"`
	// ThresholdPercent is the share that shot allowed.
	ThresholdPercent *float64 `json:"threshold_percent,omitempty"`
	// Error describes a failed step.
	Error string `json:"error,omitempty"`
	// Flight locates the flight recording of a failed step: the driver
	// calls, change notifications and changed frames since the step before.
	Flight string `json:"flight,omitempty"`
}

// writeFlight writes the flight recording from from on, the start of the
// step before, next to the report when the step failed or --debug-steps
// asked for every step, with the driver's state, which holds the
// application's and the display server's output.
func (e *execution) writeFlight(ctx context.Context, index int, from time.Time, t *Trace) error {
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
func (e *execution) traceFrame(ctx context.Context, index int, phase string, t *Trace) error {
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
