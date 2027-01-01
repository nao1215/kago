package flight

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// fake is a driver that answers the calls the recording wraps.
type fake struct {
	driver.Driver
	driver.Recording
	changes chan struct{}
	inputs  []gui.Input
}

func (f *fake) Launch(context.Context, driver.App) error { return nil }
func (f *fake) Input(_ context.Context, in gui.Input) error {
	f.inputs = append(f.inputs, in)
	return nil
}
func (f *fake) Resize(context.Context, int, int) error         { return nil }
func (f *fake) AwaitInputRead(context.Context) error           { return errors.New("not read") }
func (f *fake) SelectWindow(context.Context, gui.Window) error { return nil }
func (f *fake) Changes() <-chan struct{}                       { return f.changes }
func (f *fake) Stop(context.Context, time.Duration) (driver.Exit, error) {
	return driver.Exit{Signal: "SIGTERM"}, nil
}
func eventsOf(r *Recorder) map[string]event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]event{}
	for _, e := range r.events {
		out[e.Source+" "+e.Kind] = e
	}
	return out
}

func TestWrapRecordsTheCallsWithoutTypedText(t *testing.T) {
	ctx := context.Background()
	inner := &fake{changes: make(chan struct{})}
	r := New()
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
	if err := d.Resize(ctx, 320, 240); err != nil {
		t.Fatal(err)
	}
	if detail := eventsOf(r)["engine resize"].Detail; detail["width"] != 320 || detail["height"] != 240 {
		t.Fatalf("resize: %v", detail)
	}
	if err := d.AwaitInputRead(ctx); err == nil {
		t.Fatal("the driver's error was lost")
	}
	if err := d.SelectWindow(ctx, gui.Active); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Stop(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	if len(inner.inputs) != 2 || inner.inputs[0].Text != "s3cret" {
		t.Fatalf("the driver got %v", inner.inputs)
	}
	events := eventsOf(r)
	for _, kind := range []string{"driver sample", "engine launch", "engine input sent", "engine input delivered", "engine input read", "engine select window", "engine stop"} {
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

func TestWrapRecordsPosting(t *testing.T) {
	inner := &posting{}
	r := New()
	d := Wrap(inner, r)
	if err := d.Input(context.Background(), gui.Input{Kind: gui.Key, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if ms, ok := eventsOf(r)["engine input delivered"].Detail["posted_ms"].(float64); !ok || ms <= 0 {
		t.Fatalf("input delivered: %v", eventsOf(r)["engine input delivered"].Detail)
	}
}
