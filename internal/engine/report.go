package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"path/filepath"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/fsutil"
	"github.com/nao1215/kago/internal/result"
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
	err := fsutil.WriteFile(e.evidence.path(name), func(w io.Writer) error {
		return jpeg.Encode(w, thumb, &jpeg.Options{Quality: 75})
	})
	return e.evidence.link(name), unsaved(err)
}

// writeFlight writes the flight recording from from on, the start of the
// step before, next to the report when the step failed or --debug-steps
// asked for every step, with the driver's state, which holds the
// application's and the display server's output.
func (e *execution) writeFlight(ctx context.Context, index int, from time.Time, t *result.Trace) error {
	if t.Error == "" && !e.options.DebugSteps {
		return nil
	}
	name := fmt.Sprintf("%03d-flight", index+1)
	dir := e.evidence.path(name)
	if err := e.evidence.Write(dir, from); err != nil {
		return unsaved(err)
	}
	state, err := e.inspect(driver.WithoutWindowWait(ctx))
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
	if err := fsutil.WriteBytes(filepath.Join(dir, "state.json"), data); err != nil {
		return unsaved(err)
	}
	t.Flight = e.evidence.link(name, "index.html")
	return nil
}

// traceFrame records the frame before or after a step. It does not wait for
// the selected window: a step can hide it, as a key that opens a wizard in
// place of the main window, and the trace then has no frame for that phase.
func (e *execution) traceFrame(ctx context.Context, index int, phase string, t *result.Trace) error {
	start := time.Now()
	defer func() { t.CaptureDuration += time.Since(start) }()
	frame, err := e.capture(driver.WithoutWindowWait(ctx))
	if err != nil {
		e.frames.shot = frameStamp{}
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
	if err := fsutil.WriteFile(e.evidence.path(name), func(w io.Writer) error { return encoder.Encode(w, frame) }); err != nil {
		return unsaved(err)
	}
	debug := e.evidence.link(name)
	state, err := e.inspect(ctx)
	if err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := fsutil.WriteBytes(e.evidence.path(fmt.Sprintf("%03d-%s-state.json", index+1, phase)), data); err != nil {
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
