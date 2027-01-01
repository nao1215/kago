package flight

import (
	"context"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// device is a driver whose calls from the engine and change notifications
// go into a recording. Captures are not among them: the engine records each
// with whether it changed the screen, which only the engine decides.
type device struct {
	driver.Driver
	rec *Recorder
	// poster is the driver when it reports when it began posting input.
	poster  driver.Poster
	once    sync.Once
	changes chan struct{}
}

// Wrap returns d recording its calls and change notifications into r.
func Wrap(d driver.Driver, r *Recorder) driver.Driver {
	wrapped := &device{Driver: d, rec: r}
	if poster, ok := d.(driver.Poster); ok {
		wrapped.poster = poster
	}
	return wrapped
}

// Launch starts the application.
func (d *device) Launch(ctx context.Context, app driver.App) error {
	start := time.Now()
	err := d.Driver.Launch(ctx, app)
	d.rec.call("launch", start, err, nil)
	return err
}

// Resize records the requested logical client size and the driver's result.
func (d *device) Resize(ctx context.Context, width, height int) error {
	start := time.Now()
	err := d.Driver.Resize(ctx, width, height)
	d.rec.call("resize", start, err, map[string]any{"width": width, "height": height})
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
	if posted, ok := d.posted(); ok {
		// The time the driver spent finding and raising the window first.
		delivered = map[string]any{"posted_ms": millis(posted.Sub(start))}
	}
	d.rec.call("input delivered", start, err, delivered)
	return err
}

// SetClipboard replaces what the clipboard holds. Text is recorded by its
// length only: it can hold a secret variable.
func (d *device) SetClipboard(ctx context.Context, c driver.Clipboard) error {
	start := time.Now()
	err := d.Driver.SetClipboard(ctx, c)
	d.rec.call("set clipboard", start, err, map[string]any{"text_bytes": len(c.Text), "png_bytes": len(c.PNG), "files": len(c.Files)})
	return err
}

// AwaitInputRead waits until the application read the input sent so far.
func (d *device) AwaitInputRead(ctx context.Context) error {
	start := time.Now()
	err := d.Driver.AwaitInputRead(ctx)
	d.rec.call("input read", start, err, nil)
	return err
}

// SelectWindow selects the window later steps act on.
func (d *device) SelectWindow(ctx context.Context, w gui.Window) error {
	start := time.Now()
	err := d.Driver.SelectWindow(ctx, w)
	if w != "" || err != nil {
		d.rec.call("select window", start, err, map[string]any{"window": string(w)})
	}
	return err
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
	d.rec.call("stop", start, err, map[string]any{"signal": exit.Signal, "code": exit.Code})
	return exit, err
}

// posted returns when the driver began posting the last input, when it
// reports that.
func (d *device) posted() (time.Time, bool) {
	if d.poster == nil {
		return time.Time{}, false
	}
	return d.poster.Posted()
}
