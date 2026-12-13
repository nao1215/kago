package flight

import (
	"context"
	"errors"
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
)

// fake is a driver that answers the calls the recording wraps.
type fake struct {
	driver.Driver
	driver.Recording
	changes chan struct{}
	inputs  []driver.Input
	frame   *image.RGBA
}

func (f *fake) Launch(context.Context, driver.App) error { return nil }
func (f *fake) Input(_ context.Context, in driver.Input) error {
	f.inputs = append(f.inputs, in)
	return nil
}
func (f *fake) AwaitInputRead(context.Context) error              { return errors.New("not read") }
func (f *fake) SelectWindow(context.Context, driver.Window) error { return nil }
func (f *fake) Capture(context.Context) (*image.RGBA, error)      { return f.frame, nil }
func (f *fake) Changes() <-chan struct{}                          { return f.changes }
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
	inner := &fake{changes: make(chan struct{}), frame: solid(color.RGBA{R: 9, A: 255}, 2, 2)}
	r := New()
	inner.Record(r.Event)
	d := Wrap(inner, r)
	inner.Event("sample", map[string]any{"ms": 3})
	if err := d.Launch(ctx, driver.App{}); err != nil {
		t.Fatal(err)
	}
	if err := d.Input(ctx, driver.Input{Kind: driver.Type, Text: "s3cret"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Input(ctx, driver.Input{Kind: driver.Click, Points: []int{3, 4}, Button: driver.Right, Count: 2, Modifiers: []driver.Modifier{"ctrl"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.AwaitInputRead(ctx); err == nil {
		t.Fatal("the driver's error was lost")
	}
	if err := d.SelectWindow(ctx, driver.Active); err != nil {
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
		if e.Kind == "input sent" && e.Detail["input"] == string(driver.Type) {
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
	r := New()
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
	inspector, ok := Wrap(inspectless{}, New()).(driver.Inspector)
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
	n uint64
}

func (c counting) FrameChanges() (uint64, bool) { return c.n, true }

func TestWrapForwardsFrameChanges(t *testing.T) {
	watcher, ok := Wrap(counting{n: 3}, New()).(driver.FrameWatcher)
	if !ok {
		t.Fatal("the wrapped driver does not count frame changes")
	}
	if n, ok := watcher.FrameChanges(); n != 3 || !ok {
		t.Fatalf("FrameChanges = %d, %t", n, ok)
	}
	watcher, ok = Wrap(inspectless{}, New()).(driver.FrameWatcher)
	if !ok {
		t.Fatal("the wrapped driver without a count does not answer FrameChanges")
	}
	if n, ok := watcher.FrameChanges(); n != 0 || ok {
		t.Fatalf("FrameChanges of a driver without a count = %d, %t", n, ok)
	}
}

// posting is a driver that posts each input a moment after Input begins.
type posting struct {
	driver.Driver
	posted time.Time
}

func (p *posting) Input(context.Context, driver.Input) error {
	p.posted = time.Now().Add(5 * time.Millisecond)
	return nil
}

func (p *posting) Posted() (time.Time, bool) { return p.posted, !p.posted.IsZero() }

func TestWrapForwardsAndRecordsPosting(t *testing.T) {
	inner := &posting{}
	r := New()
	d := Wrap(inner, r)
	if _, ok := d.Posted(); ok {
		t.Fatal("a posting time before any input")
	}
	if err := d.Input(context.Background(), driver.Input{Kind: driver.Key, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if posted, ok := d.Posted(); !ok || !posted.Equal(inner.posted) {
		t.Fatalf("Posted = %v, %t", posted, ok)
	}
	if ms, ok := eventsOf(r)["engine input delivered"].Detail["posted_ms"].(float64); !ok || ms <= 0 {
		t.Fatalf("input delivered: %v", eventsOf(r)["engine input delivered"].Detail)
	}
	if _, ok := Wrap(inspectless{}, New()).Posted(); ok {
		t.Fatal("a posting time from a driver that does not report one")
	}
}
