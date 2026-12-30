package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/spec"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"pgregory.net/rapid"

	"github.com/nao1215/kago/internal/driver"
)

func TestMetricsContract(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile("testdata/himorime-metrics.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "metrics.json")
	rapid.Check(t, func(t *rapid.T) {
		values := rapid.SliceOfN(rapid.Int64Range(1, 1000000000), 1, 20).Draw(t, "samples")
		rss := uint64(4096)
		result := Result{Name: "Case", RSSEnd: &rss}
		for _, value := range values {
			// #nosec G115 -- The generator restricts value to 0..1000000000.
			result.Steps = append(result.Steps, Trace{Measurement: &Measurement{Name: "case.op", Duration: time.Duration(value), RSS: uint64(value)}})
		}
		if err := WriteMetrics(path, []Result{result}); err != nil {
			t.Fatal(err)
		}
		// #nosec G304 -- The metrics file is inside the test directory.
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var document any
		if err := json.Unmarshal(data, &document); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(document); err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		var metrics struct {
			Metrics []struct{ Name string }
		}
		if err := json.Unmarshal(data, &metrics); err != nil {
			t.Fatal(err)
		}
		for _, metric := range metrics.Metrics {
			name := metric.Name
			if seen[name] {
				t.Fatal("duplicate metric", name)
			}
			seen[name] = true
		}
		reverse := append([]Trace(nil), result.Steps...)
		for i, j := 0, len(reverse)-1; i < j; i, j = i+1, j-1 {
			reverse[i], reverse[j] = reverse[j], reverse[i]
		}
		again := result
		again.Steps = reverse
		if !reflect.DeepEqual(measurements([]Result{result}), measurements([]Result{again})) {
			t.Fatal("median depends on order")
		}
	})
}

func TestMetricBoundaries(t *testing.T) {
	if median([]float64{1, 9, 3, 5}) != 4 || median([]float64{9, 1, 3}) != 3 {
		t.Fatal("wrong median")
	}
	if median([]float64{math.MaxFloat64, math.MaxFloat64}) != math.MaxFloat64 {
		t.Fatal("median overflow")
	}
	stale := filepath.Join(t.TempDir(), "metrics.json")
	if err := os.WriteFile(stale, []byte(`{"format": "himorime-metrics/1", "metrics": []}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := WriteMetrics(stale, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale measurements survived failed startup")
	}

	rss := uint64(1)
	dir := t.TempDir()
	if err := WriteMetrics(dir, []Result{{Name: "ok", RSSEnd: &rss}}); err == nil {
		t.Fatal("directory overwritten")
	}
	// Without samples there is nothing to write: an absent output stays
	// absent, and a directory at the output path is refused, not removed.
	missing := filepath.Join(t.TempDir(), "metrics.json")
	if err := WriteMetrics(missing, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatal("metrics written without samples", err)
	}
	if err := WriteMetrics(dir, nil); err == nil || !strings.Contains(err.Error(), "metrics output is a directory") {
		t.Fatalf("directory output without samples: %v", err)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatal("directory output removed", err)
	}
}

type measuredDriver struct {
	*fakeDriver
	rss     []uint64
	calls   int
	value   byte
	inputAt time.Time
}

func (d *measuredDriver) Input(_ context.Context, _ gui.Input) error {
	d.inputAt = time.Now()
	d.value++
	d.changes <- struct{}{}
	return nil
}
func (d *measuredDriver) Capture(context.Context) (*image.RGBA, error) {
	f := image.NewRGBA(image.Rect(0, 0, 8, 8))
	f.Pix[0] = d.value
	f.Pix[len(f.Pix)-1] = 255 // an opaque corner keeps the window painted
	return f, nil
}
func (d *measuredDriver) Memory(context.Context) (uint64, error) {
	n := d.rss[min(d.calls, len(d.rss)-1)]
	d.calls++
	return n, nil
}

func TestRepeatedMeasurementsAndFailureOutput(t *testing.T) {
	for _, growth := range []uint64{120, 200} {
		suite, options := makeSpec(t)
		key := "x"
		suite.Scenarios[0].Steps = []spec.Step{{Repeat: &spec.Repeat{Count: 2, Steps: []spec.Step{{Key: &key, Record: &spec.Record{Name: "op"}}}}}}
		suite.Scenarios[0].Assert = &spec.Assert{RSSGrowth: &spec.RSSGrowth{Record: &spec.Record{Name: "op"}, Lte: 1.5}}
		d := &measuredDriver{fakeDriver: newFake(), rss: []uint64{100, growth, 300}}
		result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
		if (growth == 200) != (result.Error != "") || result.Execution {
			t.Fatal(result.Error)
		}
		if len(result.Steps) != 2 || result.RSSEnd == nil || *result.RSSEnd != 300 {
			t.Fatal(result)
		}
		for i, trace := range result.Steps {
			if trace.Measurement.Sample != i+1 {
				t.Fatal("sample ordinal lost", trace.Measurement)
			}
		}
		if err := WriteMetrics(filepath.Join(t.TempDir(), "metrics.json"), []Result{result}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestMeasuredLatencyExcludesQuiet proves a measured input ends when the
// changed frame was captured, not when the quiet interval confirmed it: the
// end lies between the capture that first showed the change and the next
// capture, which the quiet interval wakes. The comparisons use the captures'
// own times, so a slow machine cannot fail them.
func TestMeasuredLatencyExcludesQuiet(t *testing.T) {
	changes := make(chan struct{}, 1)
	start := time.Now()
	visible := 30 * time.Millisecond
	quiet := 100 * time.Millisecond
	var captures []time.Time
	changedAt := -1
	frame := func(context.Context) (*image.RGBA, error) {
		captures = append(captures, time.Now())
		f := image.NewRGBA(image.Rect(0, 0, 1, 1))
		if time.Since(start) > visible {
			f.Pix[0] = 255
			if changedAt < 0 {
				changedAt = len(captures) - 1
			}
		}
		return f, nil
	}
	initial, err := frame(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	timer := time.AfterFunc(visible+5*time.Millisecond, func() { changes <- struct{}{} })
	defer timer.Stop()
	last, err := settle(context.Background(), changes, frame, nil, nil, quiet, time.Minute, initial, start)
	returned := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	if changedAt < 1 || changedAt+1 >= len(captures) {
		t.Fatalf("change captured at %d of %d captures", changedAt, len(captures))
	}
	if last.Before(captures[changedAt]) || !last.Before(captures[changedAt+1]) {
		t.Fatal("latency is not the capture of the changed frame", last.Sub(captures[changedAt]), captures[changedAt+1].Sub(last))
	}
	if last.Sub(start) < visible {
		t.Fatal("latency ends before the change was visible", last.Sub(start))
	}
	if returned.Sub(last) < quiet {
		t.Fatal("quiet confirmation omitted", returned.Sub(last))
	}
}

func TestRepeatFailureKeepsCompletedSamples(t *testing.T) {
	suite, options := makeSpec(t)
	key := "x"
	suite.Scenarios[0].Steps = []spec.Step{{Repeat: &spec.Repeat{Count: 3, Steps: []spec.Step{{Key: &key, Record: &spec.Record{Name: "op"}}, {Shot: &spec.Shot{AllowBlank: true, Name: "missing"}}}}}}
	d := &measuredDriver{fakeDriver: newFake(), rss: []uint64{100, 120}}
	result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
	if result.Error == "" || result.Execution || len(result.Steps) != 2 {
		t.Fatal("repeat continued after failure", result)
	}
	metrics := measurements([]Result{result})
	if len(metrics) != 3 || metrics[1].Name != "test.op.rss" || metrics[1].Value != 100 || metrics[2].Value != 120 {
		t.Fatal(metrics)
	}
	if err := WriteMetrics(filepath.Join(t.TempDir(), "failure.json"), []Result{result}); err != nil {
		t.Fatal(err)
	}
}

func TestGrowthBoundaries(t *testing.T) {
	scenario := spec.Scenario{Name: "case", Assert: &spec.Assert{RSSGrowth: &spec.RSSGrowth{Record: &spec.Record{Name: "op"}, Lte: 1.5}}}
	for _, tc := range []struct {
		first, last uint64
		fails       bool
	}{{100, 150, false}, {100, 151, true}, {0, 0, false}, {0, 1, true}} {
		// Unmeasured steps and other measures between the samples are skipped.
		traces := []Trace{{Measurement: &Measurement{Name: "case.op", RSS: tc.first}}, {}, {Measurement: &Measurement{Name: "case.other", RSS: 1 << 40}}, {Measurement: &Measurement{Name: "case.op", RSS: tc.last}}}
		if (checkGrowth(scenario, traces) != nil) != tc.fails {
			t.Fatal(tc)
		}
	}
}

func TestNestedRepeatOrder(t *testing.T) {
	suite, options := makeSpec(t)
	outer, inner := "x", "r"
	suite.Scenarios[0].Steps = []spec.Step{{Repeat: &spec.Repeat{Count: 2, Steps: []spec.Step{{Key: &outer}, {Repeat: &spec.Repeat{Count: 2, Steps: []spec.Step{{Key: &inner}}}}}}}}
	result := runFake(t, suite, options, newFake())
	if result.Error != "" {
		t.Fatal(result.Error)
	}
	var keys []string
	for _, trace := range result.Steps {
		keys = append(keys, *trace.Step.Key)
	}
	if !reflect.DeepEqual(keys, []string{"x", "r", "r", "x", "r", "r"}) {
		t.Fatal("repeat ordering", keys)
	}
}

// changingDriver keeps changing its frame after input and publishes a delayed ready signal.
type changingDriver struct {
	*measuredDriver
	signal string
	active bool
	writes chan error
}

func (d *changingDriver) Input(ctx context.Context, in gui.Input) error {
	if err := d.measuredDriver.Input(ctx, in); err != nil {
		return err
	}
	d.active = true
	signal := filepath.Join(d.launched.Dir, d.signal)
	if err := os.WriteFile(signal, []byte("busy"), 0600); err != nil {
		return err
	}
	time.AfterFunc(25*time.Millisecond, func() {
		// A scenario that failed early has removed its workdir already.
		if err := os.WriteFile(signal, []byte("idle"), 0600); !errors.Is(err, os.ErrNotExist) {
			d.writes <- err
			return
		}
		d.writes <- nil
	})
	return nil
}

func (d *changingDriver) Capture(ctx context.Context) (*image.RGBA, error) {
	if d.active {
		d.value++
		select {
		case d.changes <- struct{}{}:
		default:
		}
	}
	return d.measuredDriver.Capture(ctx)
}

// TestRecordUntil ends a record at its until condition: only the file that
// the application writes after the input completes it, a value from before
// the input does not, and a masked or matching screen shows no change.
func TestRecordUntil(t *testing.T) {
	for _, kind := range []string{"file", "pixels", "screen", "settling", "timeout"} {
		t.Run(kind, func(t *testing.T) {
			suite, options := makeSpec(t)
			file := "ready"
			suite.App.Idle = &spec.Idle{File: file, Equals: new("idle"), StableFor: dur("10ms"), Timeout: dur("1s")}
			suite.App.Fixtures = []spec.Fixture{{Path: file, Content: "idle"}}
			suite.Settling = spec.Settling{StableFor: dur("10ms"), Timeout: dur("60ms")}
			key := "a"
			until := map[string]*spec.Until{
				"file": {File: file, Equals: new("idle"), StableFor: dur("10ms"), Timeout: dur("1s")}, "timeout": {File: file, Equals: new("idle"), Timeout: dur("5ms")},
				"pixels": {Pixels: spec.Unchanged, StableFor: dur("10ms"), Timeout: dur("60ms"), Masks: rects([]int{0, 0, 8, 8})},
				"screen": {Screen: "target"},
			}[kind]
			steps := []spec.Step{{Key: &key, Record: &spec.Record{Name: "animation", Until: until}}}
			if kind == "screen" {
				steps = append(steps, spec.Step{Shot: &spec.Shot{Name: "target", AllowBlank: true, Masks: rects([]int{0, 0, 8, 8})}})
				path := filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "target.png")
				if err := savePNG(path, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
					t.Fatal(err)
				}
			}
			suite.Scenarios[0].Steps = steps
			d := &changingDriver{measuredDriver: &measuredDriver{fakeDriver: newFake(), rss: []uint64{100}}, signal: file, writes: make(chan error, 1)}
			result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
			if err := <-d.writes; err != nil {
				t.Fatal(err)
			}
			failed := kind != "file"
			if (result.Error != "") != failed {
				t.Fatal(result.Error)
			}
			if failed {
				if (kind == "pixels" || kind == "screen") && !strings.Contains(result.Error, "no visible change after input") {
					t.Fatal(result.Error)
				}
				if result.Steps[0].Measurement != nil {
					t.Fatal("failed completion exported a sample")
				}
				return
			}
			if len(result.Steps) != 1 || result.Steps[0].Measurement == nil || result.Steps[0].Reason != "recorded until file" {
				t.Fatal("missing measurement", result)
			}
			if m := result.Steps[0].Measurement; m.Duration < 25*time.Millisecond || result.Steps[0].WaitDuration+result.Steps[0].InputDuration-m.Duration < 10*time.Millisecond {
				t.Fatal("file endpoint includes hold or precedes signal", m)
			}
		})
	}
}

// TestRecordInsideRepeats records each execution of a recorded input in
// nested repeats, each ended by its own until.
func TestRecordInsideRepeats(t *testing.T) {
	suite, options := makeSpec(t)
	key := "x"
	suite.Settling.Timeout = dur("1s")
	suite.Scenarios[0].Settling = &spec.Settling{StableFor: dur("1ms"), Timeout: dur("1s")}
	until := &spec.Until{Pixels: spec.Unchanged, StableFor: dur("2ms"), Timeout: dur("1s")}
	suite.Scenarios[0].Steps = []spec.Step{
		{Repeat: &spec.Repeat{Count: 2, Steps: []spec.Step{
			{Repeat: &spec.Repeat{Count: 1, Steps: []spec.Step{{Key: &key, Record: &spec.Record{Name: "op", Until: until}}}}},
		}}},
	}
	if data, err := spec.Format(suite); err != nil {
		t.Fatal(err)
	} else if _, err := spec.Parse(suite.Path, data); err != nil {
		t.Fatal(err)
	}
	d := &measuredDriver{fakeDriver: newFake(), rss: []uint64{100}}
	result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
	if result.Error != "" || len(result.Steps) != 2 || d.calls != 3 {
		t.Fatal("repeated record lost", result, d.calls)
	}
	for _, trace := range result.Steps {
		if trace.Measurement == nil || trace.Reason != "recorded until stable" {
			t.Fatal("record not ended by its until", result.Steps)
		}
	}
}

type delayedScreenDriver struct {
	*measuredDriver
	painted atomic.Bool
}

func (d *delayedScreenDriver) Input(context.Context, gui.Input) error {
	time.AfterFunc(25*time.Millisecond, func() {
		d.painted.Store(true)
		d.changes <- struct{}{}
	})
	return nil
}

func (d *delayedScreenDriver) Capture(context.Context) (*image.RGBA, error) {
	frame := image.NewRGBA(image.Rect(0, 0, 8, 8))
	frame.Pix[len(frame.Pix)-1] = 255 // an opaque corner keeps the window painted
	if d.painted.Load() {
		frame.Pix[0], frame.Pix[3] = 255, 255
	}
	return frame, nil
}

func TestMeasuredScreenCompletion(t *testing.T) {
	suite, options := makeSpec(t)
	key := "d"
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key, Record: &spec.Record{Name: "paint", Until: &spec.Until{Screen: "target", Timeout: dur("1s")}}}, {Shot: &spec.Shot{Name: "target"}}}
	d := &delayedScreenDriver{measuredDriver: &measuredDriver{fakeDriver: newFake(), rss: []uint64{100}}}
	d.painted.Store(true)
	target, err := d.Capture(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	d.painted.Store(false)
	if err := savePNG(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "target.png"), target); err != nil {
		t.Fatal(err)
	}
	// One differing pixel must prevent the approved screen from matching early.
	suite.Threshold.Percent = new(float64(0))
	result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
	if result.Error != "" || len(result.Steps) != 2 || result.Steps[0].Measurement == nil {
		t.Fatal(result)
	}
	if m := result.Steps[0].Measurement; m.Duration < 25*time.Millisecond {
		t.Fatal("screen completion preceded the matching frame", m)
	}
	if result.Steps[0].Reason != "recorded until approved image" || !d.painted.Load() {
		t.Fatal("screen until omitted", result)
	}
}

func TestNoVisibleChangeRejectsSample(t *testing.T) {
	for _, masked := range []bool{false, true} {
		t.Run(fmt.Sprint(masked), func(t *testing.T) {
			suite, options := makeSpec(t)
			red, noop := "red", "x"
			suite.Scenarios[0].Steps = []spec.Step{{Key: &red, Record: &spec.Record{Name: "good"}}, {Key: &noop, Record: &spec.Record{Name: "unobserved"}}}
			if masked {
				suite.Scenarios[0].Steps[1].Key = &red
				suite.Scenarios[0].Steps[1].Record.Until = &spec.Until{Pixels: spec.Unchanged, StableFor: dur("1ms"), Timeout: dur("1s"), Masks: rects([]int{0, 0, 8, 8})}
			}
			result := runFake(t, suite, options, newFake())
			if !result.Execution || !strings.Contains(result.Error, "KGO4002") || !strings.Contains(result.Error, `record "test.unobserved": no visible change after input`) {
				t.Fatal(result.Error)
			}
			if result.Steps[1].Measurement != nil || result.Steps[0].Measurement == nil {
				t.Fatal("invalid sample retained or prior sample lost", result)
			}
			path := filepath.Join(t.TempDir(), "metrics.json")
			if err := WriteMetrics(path, []Result{result}); err != nil {
				t.Fatal(err)
			}
			if got := measurements([]Result{result}); len(got) != 3 || got[0].Name != "test.good" {
				t.Fatal(got)
			}
		})
	}
}

func TestMeasuredFileRejectsUnchangedFile(t *testing.T) {
	suite, options := makeSpec(t)
	suite.App.Fixtures = []spec.Fixture{{Path: "ready", Content: "idle"}}
	key := "x"
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key, Record: &spec.Record{Name: "unchanged", Until: &spec.Until{File: "ready", Equals: new("idle"), StableFor: dur("10ms"), Timeout: dur("200ms")}}}}
	result := runFake(t, suite, options, newFake())
	if !strings.Contains(result.Error, `KGO4002: record "test.unchanged": record.until.file `) || !strings.Contains(result.Error, "the file did not change after the input") || result.Steps[0].Measurement != nil {
		t.Fatal("stale file exported as a duration", result)
	}
}

// lateDriver repaints once, late after each input, as a busy application
// whose first frame after the input comes after several quiet intervals.
type lateDriver struct {
	*measuredDriver
	late time.Duration
	mu   sync.Mutex
}

func (d *lateDriver) Input(context.Context, gui.Input) error {
	time.AfterFunc(d.late, func() {
		d.mu.Lock()
		d.value++
		d.mu.Unlock()
		d.changes <- struct{}{}
	})
	return nil
}

func (d *lateDriver) Capture(ctx context.Context) (*image.RGBA, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.measuredDriver.Capture(ctx)
}

// TestMeasuredInputWaitsForTheFirstChange proves a measured input waits for
// its first visible change until the settling timeout, not for one quiet
// interval: the application repaints after three quiet intervals.
func TestMeasuredInputWaitsForTheFirstChange(t *testing.T) {
	for _, completion := range []string{"settling", "stable_for"} {
		t.Run(completion, func(t *testing.T) {
			suite, options := makeSpec(t)
			suite.Settling = spec.Settling{StableFor: dur("100ms"), Timeout: dur("5s")}
			key := "x"
			suite.Scenarios[0].Steps = []spec.Step{{Key: &key, Record: &spec.Record{Name: "late"}}}
			if completion == "stable_for" {
				suite.Scenarios[0].Steps = append(suite.Scenarios[0].Steps, spec.Step{Wait: &spec.Wait{StableFor: dur("100ms"), Timeout: dur("5s")}})
			}
			d := &lateDriver{measuredDriver: &measuredDriver{fakeDriver: newFake(), rss: []uint64{100}}, late: 300 * time.Millisecond}
			result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
			if result.Error != "" {
				t.Fatal(result.Error)
			}
			if m := result.Steps[0].Measurement; m == nil || m.Duration < 300*time.Millisecond {
				t.Fatalf("measurement %+v ended before the change", m)
			}
		})
	}
}

// preparingDriver takes prepare to find and raise the window before it
// posts each input, and reports when it posted.
type preparingDriver struct {
	*measuredDriver
	prepare time.Duration
	posted  time.Time
}

func (d *preparingDriver) Input(ctx context.Context, in gui.Input) error {
	<-time.After(d.prepare)
	d.posted = time.Now()
	return d.measuredDriver.Input(ctx, in)
}

func (d *preparingDriver) Posted() (time.Time, bool) { return d.posted, !d.posted.IsZero() }

// TestMeasuredLatencyStartsWhenPosted proves a recorded input's latency
// starts when the driver posted it: the time the driver took to prepare
// stays in the input's delivery time and out of the sample.
func TestMeasuredLatencyStartsWhenPosted(t *testing.T) {
	suite, options := makeSpec(t)
	key := "x"
	suite.Scenarios[0].Steps = []spec.Step{{Key: &key, Record: &spec.Record{Name: "op"}}}
	prepare := 300 * time.Millisecond
	d := &preparingDriver{measuredDriver: &measuredDriver{fakeDriver: newFake(), rss: []uint64{100}}, prepare: prepare}
	result := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
	if result.Error != "" {
		t.Fatal(result.Error)
	}
	trace := result.Steps[0]
	if trace.InputDuration < prepare {
		t.Fatal("delivery omits the preparation", trace.InputDuration)
	}
	// The fake repaints as it posts, so the sample is one capture long.
	if m := trace.Measurement; m == nil || m.Duration >= prepare {
		t.Fatalf("measurement %+v includes the preparation", m)
	}
}

// TestMetricsOutputKeepsAForeignFile proves --metrics-out replaces or
// removes only an empty file or earlier metrics: a file of other content,
// such as a spec given as the output by mistake, is kept and refused,
// whether or not the run measured anything.
func TestMetricsOutputKeepsAForeignFile(t *testing.T) {
	rss := uint64(1)
	measured := []Result{{Name: "ok", RSSEnd: &rss}}
	for _, test := range []struct {
		name    string
		content string
		results []Result
		keep    bool
	}{
		{name: "spec without samples", content: "version: \"1\"\n", keep: true},
		{name: "spec with samples", content: "version: \"1\"\n", results: measured, keep: true},
		{name: "other JSON", content: `{"format": "other"}`, keep: true},
		{name: "empty file", content: ""},
		{name: "earlier metrics with samples", content: `{"format": "himorime-metrics/1", "metrics": []}`, results: measured},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "out")
			if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			err := WriteMetrics(path, test.results)
			// #nosec G304 -- The path lies in the test-owned temporary directory.
			data, readErr := os.ReadFile(path)
			if !test.keep {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			want := "metrics output " + path + " is not a himorime-metrics/1 file; choose another path or remove it"
			if err == nil || err.Error() != want {
				t.Fatalf("error %v, want %q", err, want)
			}
			if readErr != nil || string(data) != test.content {
				t.Fatalf("file changed: %q, %v", data, readErr)
			}
		})
	}
}
