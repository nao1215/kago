package cli

import (
	"context"
	"errors"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/engine"
	"github.com/nao1215/kago/internal/spec"
)

// stillDriver is a display whose application starts, shows one frame and
// never changes.
type stillDriver struct{ changes chan struct{} }

func (d *stillDriver) Launch(context.Context, driver.App) error          { return nil }
func (d *stillDriver) Input(context.Context, driver.Input) error         { return nil }
func (d *stillDriver) AwaitInputRead(context.Context) error              { return nil }
func (d *stillDriver) ActiveClient() uint64                              { return 0 }
func (d *stillDriver) SelectWindow(context.Context, driver.Window) error { return nil }
func (d *stillDriver) Capture(context.Context) (*image.RGBA, error) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	// One other pixel: a uniform frame is an unpainted window, which the
	// engine waits on.
	img.Pix[0] = 0x10
	return img, nil
}
func (d *stillDriver) Changes() <-chan struct{}               { return d.changes }
func (d *stillDriver) Memory(context.Context) (uint64, error) { return 1, nil }
func (d *stillDriver) Output() (string, <-chan struct{})      { return "", nil }
func (d *stillDriver) Stop(context.Context, time.Duration) (driver.Exit, error) {
	return driver.Exit{}, nil
}
func (d *stillDriver) Close() error { return nil }

// flakyFactory fails to start a display for the first fails calls.
func flakyFactory(fails int) driver.Factory {
	calls := 0
	return func(context.Context, int, int) (driver.Driver, error) {
		calls++
		if calls <= fails {
			return nil, errors.New("display did not start")
		}
		return &stillDriver{changes: make(chan struct{})}, nil
	}
}

func retryJob(t *testing.T) job {
	t.Helper()
	path := filepath.Join(t.TempDir(), "retry.kago.yaml")
	source := "version: '1'\napp: {command: app, size: [4, 4]}\nscenarios:\n  - name: once\n    steps:\n      - wait: {delay: 1ms}\n"
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	suite, err := spec.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return job{suite: suite, scenario: suite.Scenarios[0]}
}

func TestRunScenarioRetriesAFailure(t *testing.T) {
	artifacts := t.TempDir()
	options := engine.Options{Platform: "test", Artifacts: artifacts}
	r := runScenario(context.Background(), retryJob(t), flakyFactory(1), options, policy{retries: 2})
	if r.Error != "" || !r.Flaky || r.Attempts != 2 || r.Passes != 1 {
		t.Fatalf("result %+v, want flaky after 2 attempts", r)
	}
	if statusOf(r) != flaky || exitCode([]engine.Result{r}, false) != 1 || exitCode([]engine.Result{r}, true) != 0 {
		t.Fatal("a flaky scenario does not fail the run, or --allow-flaky does not pass it")
	}
	r = runScenario(context.Background(), retryJob(t), flakyFactory(9), options, policy{retries: 2})
	if r.Error == "" || r.Flaky || r.Attempts != 3 || r.Passes != 0 {
		t.Fatalf("result %+v, want a failure after 3 attempts", r)
	}
	r = runScenario(context.Background(), retryJob(t), flakyFactory(0), options, policy{retries: 2})
	if r.Error != "" || r.Attempts != 0 {
		t.Fatalf("result %+v, want one passing run", r)
	}
}

func TestRunScenarioRepeats(t *testing.T) {
	artifacts := t.TempDir()
	options := engine.Options{Platform: "test", Artifacts: artifacts}
	r := runScenario(context.Background(), retryJob(t), flakyFactory(0), options, policy{repeat: 3})
	if r.Error != "" || r.Flaky || r.Attempts != 3 || r.Passes != 3 {
		t.Fatalf("result %+v, want 3 passing runs", r)
	}
	if len(r.EarlierRuns) != 2 || r.EarlierRuns[0] != "once.attempt-1" {
		t.Fatalf("earlier runs %q", r.EarlierRuns)
	}
	for _, run := range r.EarlierRuns {
		if _, err := os.Stat(filepath.Join(artifacts, run)); err != nil {
			t.Fatal(err)
		}
	}
	r = runScenario(context.Background(), retryJob(t), flakyFactory(1), options, policy{repeat: 3})
	if !r.Flaky || r.Passes != 2 {
		t.Fatalf("result %+v, want flaky with 2 of 3 passes", r)
	}
}
