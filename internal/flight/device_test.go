package flight

import (
	"context"
	"errors"
	"image"
	"image/color"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/frame/frametest"
	"github.com/nao1215/kago/internal/gui"
)

// fake is a driver that answers the calls the recording wraps.
type fake struct {
	driver.Driver
	driver.Recording
	changes chan struct{}
	inputs  []gui.Input
	frame   *image.RGBA
}

func (f *fake) Launch(context.Context, driver.App) error { return nil }
func (f *fake) Input(_ context.Context, in gui.Input) error {
	f.inputs = append(f.inputs, in)
	return nil
}
func (f *fake) AwaitInputRead(context.Context) error           { return errors.New("not read") }
func (f *fake) SelectWindow(context.Context, gui.Window) error { return nil }
func (f *fake) Capture(context.Context) (*image.RGBA, error)   { return f.frame, nil }
func (f *fake) Changes() <-chan struct{}                       { return f.changes }
func (f *fake) Stop(context.Context, time.Duration) (driver.Exit, error) {
	return driver.Exit{Signal: "SIGTERM"}, nil
}
func (f *fake) Inspect(context.Context) (map[string]any, error) {
	return map[string]any{"application_log": "started"}, nil
}

func eventsOf(r *Recorder) map[string]Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]Event{}
	for _, e := range r.events {
		out[e.Source+" "+e.Kind] = e
	}
	return out
}

func TestWrapRecordsTheCallsWithoutTypedText(t *testing.T) {
	ctx := context.Background()
	inner := &fake{changes: make(chan struct{}), frame: frametest.Solid(2, 2, color.RGBA{R: 9, A: 255})}
	r := New(nil)
	inner.Record(r.Event)
	d := Wrap(inner, r)
	inner.Event("sample", map[string]any{"ms": 3})
	if err := d.Launch(ctx, driver.App{}); err != nil {
		t.Fatal(err)
	}
	if err := d.Input(ctx, gui.Input{Kind: gui.Type, Text: "s3cret"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Input(ctx, gui.Input{Kind: gui.Click, Points: []int{3, 4}, Button: gui.Right, Count: 2, Modifiers: []gui.Modifier{"ctrl"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.AwaitInputRead(ctx); err == nil {
		t.Fatal("the driver's error was lost")
	}
	if err := d.SelectWindow(ctx, gui.Active); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Capture(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Stop(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	if len(inner.inputs) != 2 || inner.inputs[0].Text != "s3cret" {
		t.Fatalf("the driver got %v", inner.inputs)
	}
	events := eventsOf(r)
	for _, kind := range []string{"driver sample", "engine launch", "engine input sent", "engine input delivered", "engine input read", "engine select window", "engine capture", "engine stop"} {
		if _, ok := events[kind]; !ok {
			t.Errorf("no %q event in %v", kind, events)
		}
	}
	for _, e := range r.events {
		if e.Kind == "input sent" && e.Detail["input"] == string(gui.Type) {
			if _, ok := e.Detail["text"]; ok || e.Detail["characters"] != 6 {
				t.Fatalf("typed text recorded: %v", e.Detail)
			}
		}
	}
	if events["engine input read"].Detail["error"] != "not read" {
		t.Fatalf("input read: %v", events["engine input read"].Detail)
	}
	if events["engine capture"].Detail["changed"] != true {
		t.Fatalf("capture: %v", events["engine capture"].Detail)
	}
	inspector, ok := d.(driver.Inspector)
	if !ok {
		t.Fatal("the wrapped driver does not inspect")
	}
	state, err := inspector.Inspect(ctx)
	if err != nil || state["application_log"] != "started" {
		t.Fatalf("Inspect = %v, %v", state, err)
	}
}

func TestWrapForwardsAndRecordsChanges(t *testing.T) {
	inner := &fake{changes: make(chan struct{})}
	r := New(nil)
	d := Wrap(inner, r)
	changes := d.Changes()
	inner.changes <- struct{}{}
	if _, ok := <-changes; !ok {
		t.Fatal("the change was not forwarded")
	}
	close(inner.changes)
	for range changes {
	}
	if _, ok := eventsOf(r)["driver change"]; !ok {
		t.Fatal("the change was not recorded")
	}
}

// inspectless is a driver without Inspect.
type inspectless struct{ driver.Driver }

func TestWrapInspectsNothingForADriverWithoutState(t *testing.T) {
	inspector, ok := Wrap(inspectless{}, New(nil)).(driver.Inspector)
	if !ok {
		t.Fatal("the wrapped driver does not inspect")
	}
	state, err := inspector.Inspect(context.Background())
	if state != nil || err != nil {
		t.Fatalf("Inspect = %v, %v", state, err)
	}
}

// counting is a driver that counts frame changes.
type counting struct {
	driver.Driver
	n atomic.Uint64
}

func (c *counting) FrameCounter() *atomic.Uint64 { return &c.n }

func TestWrapForwardsFrameChanges(t *testing.T) {
	d := &counting{}
	r := New(d.FrameCounter())
	watcher := Wrap(d, r)
	d.n.Add(3)
	if n, ok := watcher.FrameChanges(); n != 3 || !ok {
		t.Fatalf("FrameChanges = %d, %t", n, ok)
	}
	if n, ok := r.SampledChanges(); n != 3 || !ok {
		t.Fatalf("SampledChanges = %d, %t", n, ok)
	}
	watcher = Wrap(inspectless{}, New(nil))
	if n, ok := watcher.FrameChanges(); n != 0 || ok {
		t.Fatalf("FrameChanges of a driver without a count = %d, %t", n, ok)
	}
}

// posting is a driver that posts each input a moment after Input begins.
type posting struct {
	driver.Driver
	posted time.Time
}

func (p *posting) Input(context.Context, gui.Input) error {
	p.posted = time.Now().Add(5 * time.Millisecond)
	return nil
}

func (p *posting) Posted() (time.Time, bool) { return p.posted, !p.posted.IsZero() }

func TestWrapForwardsAndRecordsPosting(t *testing.T) {
	inner := &posting{}
	r := New(nil)
	d := Wrap(inner, r)
	if _, ok := d.Posted(); ok {
		t.Fatal("a posting time before any input")
	}
	if err := d.Input(context.Background(), gui.Input{Kind: gui.Key, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if posted, ok := d.Posted(); !ok || !posted.Equal(inner.posted) {
		t.Fatalf("Posted = %v, %t", posted, ok)
	}
	if ms, ok := eventsOf(r)["engine input delivered"].Detail["posted_ms"].(float64); !ok || ms <= 0 {
		t.Fatalf("input delivered: %v", eventsOf(r)["engine input delivered"].Detail)
	}
	if _, ok := Wrap(inspectless{}, New(nil)).Posted(); ok {
		t.Fatal("a posting time from a driver that does not report one")
	}
}
