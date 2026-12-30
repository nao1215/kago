package flight

import (
	"context"
	"image"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// device is a driver whose calls from the engine, change notifications and
// captured frames go into a recording.
type device struct {
	driver.Driver
	rec     *Recorder
	once    sync.Once
	changes chan struct{}
}

// Device is a driver whose calls are recorded. It counts frame changes,
// reports when input was posted and reports the driver's state whether or
// not the driver does: without them the count is not kept, no posting time
// is known and the state is nil.
type Device interface {
	driver.Driver
	// FrameChanges reads the sampler count used by settling.
	FrameChanges() (uint64, bool)
	driver.Poster
	driver.Inspector
}

// Wrap returns d recording its calls, change notifications and frames into r.
func Wrap(d driver.Driver, r *Recorder) Device {
	return &device{Driver: d, rec: r}
}

// call records a call of the driver that took from start until now.
func (d *device) call(kind string, start time.Time, err error, detail map[string]any) {
	if detail == nil {
		detail = map[string]any{}
	}
	detail["ms"] = millis(time.Since(start))
	if err != nil {
		detail["error"] = err.Error()
	}
	d.rec.add("engine", kind, detail)
}

// Launch starts the application.
func (d *device) Launch(ctx context.Context, app driver.App) error {
	start := time.Now()
	err := d.Driver.Launch(ctx, app)
	d.call("launch", start, err, nil)
	return err
}

// Input delivers one action. Typed text is recorded by its length only: it
// can hold a secret variable.
func (d *device) Input(ctx context.Context, in gui.Input) error {
	detail := map[string]any{"input": string(in.Kind)}
	if len(in.Points) > 0 {
		detail["points"] = in.Points
	}
	if in.Kind == gui.Type {
		detail["characters"] = utf8.RuneCountInString(in.Text)
	} else if in.Text != "" {
		detail["text"] = in.Text
	}
	if in.Button != "" {
		detail["button"] = string(in.Button)
	}
	if in.Count > 1 {
		detail["count"] = in.Count
	}
	if len(in.Modifiers) > 0 {
		detail["modifiers"] = in.Modifiers
	}
	d.rec.add("engine", "input sent", detail)
	start := time.Now()
	err := d.Driver.Input(ctx, in)
	var delivered map[string]any
	if posted, ok := d.Posted(); ok {
		// The time the driver spent finding and raising the window first.
		delivered = map[string]any{"posted_ms": millis(posted.Sub(start))}
	}
	d.call("input delivered", start, err, delivered)
	return err
}

// SetClipboard replaces what the clipboard holds. Text is recorded by its
// length only: it can hold a secret variable.
func (d *device) SetClipboard(ctx context.Context, c driver.Clipboard) error {
	start := time.Now()
	err := d.Driver.SetClipboard(ctx, c)
	d.call("set clipboard", start, err, map[string]any{"text_bytes": len(c.Text), "png_bytes": len(c.PNG), "files": len(c.Files)})
	return err
}

// AwaitInputRead waits until the application read the input sent so far.
func (d *device) AwaitInputRead(ctx context.Context) error {
	start := time.Now()
	err := d.Driver.AwaitInputRead(ctx)
	d.call("input read", start, err, nil)
	return err
}

// SelectWindow selects the window later steps act on.
func (d *device) SelectWindow(ctx context.Context, w gui.Window) error {
	start := time.Now()
	err := d.Driver.SelectWindow(ctx, w)
	if w != "" || err != nil {
		d.call("select window", start, err, map[string]any{"window": string(w)})
	}
	return err
}

// Capture returns the selected window's frame and keeps it when it changed.
func (d *device) Capture(ctx context.Context) (*image.RGBA, error) {
	start := time.Now()
	img, err := d.Driver.Capture(ctx)
	detail := map[string]any{}
	if img != nil {
		detail["size"] = []int{img.Rect.Dx(), img.Rect.Dy()}
		detail["changed"] = d.rec.keep(img)
	}
	d.call("capture", start, err, detail)
	return img, err
}

// Changes forwards the driver's change notifications, recording each.
func (d *device) Changes() <-chan struct{} {
	d.once.Do(func() {
		d.changes = make(chan struct{}, 1)
		source := d.Driver.Changes()
		go func() {
			defer close(d.changes)
			for range source {
				d.rec.add("driver", "change", nil)
				select {
				case d.changes <- struct{}{}:
				default:
				}
			}
		}()
	})
	return d.changes
}

// Stop ends the application.
func (d *device) Stop(ctx context.Context, quit time.Duration) (driver.Exit, error) {
	start := time.Now()
	exit, err := d.Driver.Stop(ctx, quit)
	d.call("stop", start, err, map[string]any{"signal": exit.Signal, "code": exit.Code})
	return exit, err
}

// FrameChanges returns the driver's count of frame changes when it keeps one.
func (d *device) FrameChanges() (uint64, bool) {
	return d.rec.SampledChanges()
}

// Posted returns when the driver began posting the last input, when it
// reports that.
func (d *device) Posted() (time.Time, bool) {
	if p, ok := d.Driver.(driver.Poster); ok {
		return p.Posted()
	}
	return time.Time{}, false
}

// Inspect returns the driver's state when the driver offers it.
func (d *device) Inspect(ctx context.Context) (map[string]any, error) {
	if inspector, ok := d.Driver.(driver.Inspector); ok {
		return inspector.Inspect(ctx)
	}
	return nil, nil
}
