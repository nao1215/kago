package cli

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/engine"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/report"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

// stillDriver is a display whose application starts, shows one frame and
// never changes.
type stillDriver struct{ changes chan struct{} }

// Exec runs nothing.
func (*stillDriver) Exec(context.Context, driver.App) ([]byte, error) { return nil, nil }

func (d *stillDriver) Launch(context.Context, driver.App) error       { return nil }
func (d *stillDriver) Input(context.Context, gui.Input) error         { return nil }
func (d *stillDriver) AwaitInputRead(context.Context) error           { return nil }
func (d *stillDriver) ActiveClient() uint64                           { return 0 }
func (d *stillDriver) SelectWindow(context.Context, gui.Window) error { return nil }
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
func (d *stillDriver) SetClipboard(context.Context, driver.Clipboard) error { return nil }
func (d *stillDriver) Close() error                                         { return nil }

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
	if statusOf(r) != flaky || exitCode([]result.Result{r}, false) != 1 || exitCode([]result.Result{r}, true) != 0 {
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

// inputFrames shows the next frame in the script on each input.
type inputFrames struct {
	stillDriver
	next  []byte
	pixel byte
}

func (d *inputFrames) Input(context.Context, gui.Input) error {
	if len(d.next) > 0 {
		d.pixel, d.next = d.next[0], d.next[1:]
	}
	return nil
}

func (d *inputFrames) Capture(ctx context.Context) (*image.RGBA, error) {
	img, err := d.stillDriver.Capture(ctx)
	img.Pix[4] = d.pixel
	return img, err
}

func (d *inputFrames) Close() error {
	close(d.changes)
	return nil
}

func frameAttempts(t *testing.T, runs ...[]byte) driver.Factory {
	t.Helper()
	return func(context.Context, int, int) (driver.Driver, error) {
		if len(runs) == 0 {
			t.Fatal("unexpected extra scenario run")
		}
		d := &inputFrames{stillDriver: stillDriver{changes: make(chan struct{})}, next: runs[0]}
		runs = runs[1:]
		return d, nil
	}
}

func approvedJob(t *testing.T, steps string, frames []byte) (job, engine.Options) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "frame.kago.yaml")
	source := "version: '1'\napp: {command: app, size: [4, 4]}\nsettling: {stable_for: 1ms}\nscenarios:\n- name: keys\n  steps:\n" + steps
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	suite, err := spec.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	j := job{suite: suite, scenario: suite.Scenarios[0]}
	options := engine.Options{Platform: "test", Artifacts: t.TempDir(), Update: true}
	r := runScenario(t.Context(), j, frameAttempts(t, frames), options, policy{})
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	options.Update = false
	return j, options
}

func TestStaleFrameDiagnostic(t *testing.T) {
	const inputs = "  - key: left\n  - key: enter\n"
	const shot = "  - shot: page\n"
	for _, tc := range []struct {
		name, steps      string
		approved, actual []byte
		stale            bool
	}{
		{"unchanged since launch", inputs + shot, []byte{10, 120}, []byte{0, 0}, true},
		{"changed", inputs + shot, []byte{10, 120}, []byte{10, 55}, false},
		{"changed and returned", inputs + shot, []byte{10, 120}, []byte{10, 0}, false},
		{"new interval after shot", "  - key: right\n  - shot: library\n" + inputs + shot, []byte{10, 55, 120}, []byte{10, 10, 10}, true},
		{"new interval after restart", "  - key: right\n  - restart: {}\n" + inputs + shot, []byte{10, 55, 120}, []byte{10, 10, 10}, true},
		{"active window", "  - key: enter\n    window: active\n" + shot, []byte{120}, []byte{0}, false},
		{"no input since shot", "  - key: right\n  - shot: {name: library, masks: [[1, 0, 1, 1]]}\n" + shot, []byte{120}, []byte{0}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j, options := approvedJob(t, tc.steps, tc.approved)
			r := runScenario(t.Context(), j, frameAttempts(t, tc.actual), options, policy{})
			if r.Execution || r.Flaky || r.Attempts != 0 || !strings.Contains(r.Error, "% changed exceeds") {
				t.Fatalf("expected a single failed comparison, got %+v", r)
			}
			f := failureOf(r)
			if (f.Code == "KGO1001") != tc.stale || strings.Contains(r.Error, "no visible change after input") != tc.stale || f.ChangedPercent == nil {
				t.Fatalf("unexpected shot diagnostic %+v", f)
			}
		})
	}
}

func TestStaleFrameRetry(t *testing.T) {
	for _, tc := range []struct {
		name, option        string
		runs                [][]byte
		attempts            int
		flaky               bool
		lastCode, firstCode string
	}{
		{"recovers", "stale-frame", [][]byte{{0}, {120}}, 2, true, "", "KGO1001"},
		{"still stale", "stale-frame", [][]byte{{0}, {0}}, 2, false, "KGO1001", "KGO1001"},
		{"changed", "stale-frame", [][]byte{{55}}, 0, false, "", ""},
		{"retry shows real difference", "stale-frame", [][]byte{{0}, {55}}, 2, false, "", "KGO1001"},
		{"default", "0", [][]byte{{0}}, 0, false, "KGO1001", ""},
		{"numeric still retries a real difference", "1", [][]byte{{55}, {120}}, 2, true, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j, options := approvedJob(t, "  - key: enter\n  - shot: page\n", []byte{120})
			var p policy
			if err := p.setRetries(tc.option); err != nil {
				t.Fatal(err)
			}
			r := runScenario(t.Context(), j, frameAttempts(t, tc.runs...), options, p)
			if r.Attempts != tc.attempts || r.Flaky != tc.flaky || (r.Error == "") != tc.flaky || r.Code != tc.lastCode || r.EarlierCodes[1] != tc.firstCode {
				t.Fatalf("unexpected result %+v", r)
			}
			results := []result.Result{r}
			if exitCode(results, false) != 1 || (exitCode(results, true) == 0) != tc.flaky {
				t.Fatalf("wrong exit status for %+v", r)
			}
			if tc.flaky && strings.Contains(flakyMessage(r, false), "KGO1001") != (tc.firstCode == "KGO1001") {
				t.Fatalf("unexpected recovery message %q", flakyMessage(r, false))
			}
			if err := report.Write(options.Artifacts, results); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(options.Artifacts, "report.json"))
			if err != nil {
				t.Fatal(err)
			}
			var rows []struct {
				Code    string
				Earlier map[string]string `json:"earlier_codes"`
			}
			if err := json.Unmarshal(data, &rows); err != nil || len(rows) != 1 || rows[0].Code != tc.lastCode || rows[0].Earlier["1"] != tc.firstCode {
				t.Fatalf("unexpected artifact report %s (%v)", data, err)
			}
			if tc.attempts > 1 {
				if len(r.EarlierRuns) != 1 {
					t.Fatalf("lost earlier run %+v", r)
				}
				if _, err := os.Stat(filepath.Join(options.Artifacts, r.EarlierRuns[0], "page-actual.png")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestStaleFrameFlag(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"run", ".", "--retry-failed", "stale-frame"}, "KGO3002"},
		{[]string{"run", "--retry-failed=stale-frame", "--repeat", "2"}, "KGO3001"},
		{[]string{"snapshot", "update", "--retry-failed", "stale-frame"}, "KGO3001"},
	} {
		var out strings.Builder
		if exit := Run(t.Context(), tc.args, &out, &out); exit != 3 || !strings.HasPrefix(out.String(), tc.code) {
			t.Fatalf("%v exited %d with %q", tc.args, exit, out.String())
		}
	}
}

// frameSample is one observation after input. The pixel is inside the shot mask.
type frameSample struct {
	pixel          byte
	missing        bool
	sampledChanges uint64
}

type sampledDriver struct {
	inputFrames
	sent    bool
	samples []frameSample
	count   atomic.Uint64
}

func (d *sampledDriver) Input(context.Context, gui.Input) error {
	d.sent = true
	return nil
}

func (d *sampledDriver) Capture(ctx context.Context) (*image.RGBA, error) {
	img, err := d.inputFrames.Capture(ctx)
	if d.sent && len(d.samples) > 0 {
		sample := d.samples[0]
		d.samples = d.samples[1:]
		d.count.Add(sample.sampledChanges)
		if sample.missing {
			return nil, driver.ErrWindowUnavailable
		}
		img.Pix[8] ^= sample.pixel
	}
	return img, err
}

func (d *sampledDriver) FrameCounter() *atomic.Uint64 { return &d.count }

func TestStaleFrameRequiresUninterruptedEvidence(t *testing.T) {
	for _, tc := range []struct {
		name    string
		settle  bool
		samples []frameSample
	}{
		{"only a settle capture changes", true, []frameSample{{pixel: 1}}},
		{"only driver samples change", true, []frameSample{{sampledChanges: 1}}},
		{"missing input boundary", false, []frameSample{{missing: true}}},
		// Without settling the captures are after input, before shot, shot and after shot.
		{"late redraw after shot", false, []frameSample{{}, {}, {}, {pixel: 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := "  - key: enter\n"
			if !tc.settle {
				steps += "    after_input: false\n"
			}
			j, options := approvedJob(t, steps+"  - shot: {name: page, masks: [[2, 0, 1, 1]]}\n", []byte{120})
			d := &sampledDriver{inputFrames: inputFrames{stillDriver: stillDriver{changes: make(chan struct{})}}, samples: tc.samples}
			used := false
			factory := func(context.Context, int, int) (driver.Driver, error) {
				if used {
					t.Fatal("retried despite conflicting evidence")
				}
				used = true
				return d, nil
			}
			r := runScenario(t.Context(), j, factory, options, policy{retries: 1, staleOnly: true})
			if r.Execution || r.Code != "" || !strings.Contains(r.Error, "% changed exceeds") || len(d.samples) > 0 {
				t.Fatalf("unexpected result %+v", r)
			}
		})
	}
}
