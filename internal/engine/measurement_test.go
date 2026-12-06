package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"pgregory.net/rapid"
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
		for _, item := range document.(map[string]any)["metrics"].([]any) {
			name := item.(map[string]any)["name"].(string)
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
	for _, name := range []string{"latency", "UPPER", "bad/name"} {
		if err := WriteMetrics(filepath.Join(t.TempDir(), "m.json"), []Result{{Steps: []Trace{{Measurement: &Measurement{Name: name}}}}}); err == nil {
			t.Fatal("invalid name accepted", name)
		}
	}
	stale := filepath.Join(t.TempDir(), "metrics.json")
	if err := os.WriteFile(stale, []byte("stale"), 0600); err != nil {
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
	negative := Result{Steps: []Trace{{Measurement: &Measurement{Name: "case.op", Duration: -1}}}}
	if err := WriteMetrics(filepath.Join(dir, "m.json"), []Result{negative}); err == nil {
		t.Fatal("negative duration accepted")
	}
}

func TestMeasurementVocabulary(t *testing.T) {
	for _, step := range []string{
		"repeat: {count: 0, steps: [{key: x}]}",
		"repeat: {count: 1001, steps: [{key: x}]}",
		"repeat: {count: 2, steps: []}",
		"repeat: {count: 2, steps: [{key: x}]}, window: active",
		"repeat: {count: 2, steps: [{key: x}]}, measure: bad",
		"shot: initial, measure: bad",
		"key: x, measure: ''",
		"key: x, measure: Upper",
		"key: x, measure: op, after_input: false",
		"key: x, measure: rss_end",
		"repeat: {count: 2, steps: [{key: x, measure: op}, {key: r, measure: op.rss}]}",
	} {
		source := strings.Replace(minimalSpec, "shot: initial", "{"+step+"}", 1)
		if _, err := Parse("bad.kago.yaml", []byte(source)); err == nil {
			t.Fatal("accepted", step)
		}
	}
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(2, 12).Draw(t, "count")
		spec, err := Parse("property.kago.yaml", []byte(minimalSpec))
		if err != nil {
			t.Fatal(err)
		}
		key := "x"
		spec.Scenarios[0].Name = "Mixed.Case-1"
		spec.Scenarios[0].Steps = []Step{{Repeat: &Repeat{Count: n, Steps: []Step{{Key: &key, Measure: "op"}}}}}
		spec.Scenarios[0].Expect = &Expect{RSSGrowth: &RSSGrowth{After: "op", AtMost: 1.5}}
		data, err := Format(spec)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse(spec.Path, data)
		if err != nil || !reflect.DeepEqual(spec, again) {
			t.Fatal(err, string(data))
		}
		names, err := MetricNames(again.Scenarios[0])
		if err != nil || names[1] != "mixed.case-1.op" {
			t.Fatal(names, err)
		}
	})
}

type measuredDriver struct {
	*fakeDriver
	rss     []uint64
	calls   int
	value   byte
	inputAt time.Time
}

func (d *measuredDriver) Input(_ context.Context, _ driver.Input) error {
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
		spec, options := makeSpec(t)
		key := "x"
		spec.Scenarios[0].Steps = []Step{{Repeat: &Repeat{Count: 2, Steps: []Step{{Key: &key, Measure: "op"}}}}}
		spec.Scenarios[0].Expect = &Expect{RSSGrowth: &RSSGrowth{After: "op", AtMost: 1.5}}
		d := &measuredDriver{fakeDriver: newFake(), rss: []uint64{100, growth, 300}}
		result := Run(context.Background(), spec, spec.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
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

func TestMeasuredLatencyExcludesQuiet(t *testing.T) {
	changes := make(chan struct{}, 1)
	start := time.Now()
	frame := func(context.Context) (*image.RGBA, error) {
		f := image.NewRGBA(image.Rect(0, 0, 1, 1))
		if time.Since(start) > 30*time.Millisecond {
			f.Pix[0] = 255
		}
		return f, nil
	}
	initial, _ := frame(context.Background())
	timer := time.AfterFunc(35*time.Millisecond, func() { changes <- struct{}{} })
	defer timer.Stop()
	last, err := settle(context.Background(), changes, frame, nil, 100*time.Millisecond, time.Second, initial, start)
	if err != nil {
		t.Fatal(err)
	}
	if last.Sub(start) < 30*time.Millisecond || last.Sub(start) > 90*time.Millisecond {
		t.Fatal("latency included quiet", last.Sub(start))
	}
	if time.Since(last) < 100*time.Millisecond {
		t.Fatal("quiet confirmation omitted")
	}
}

func TestRepeatFailureKeepsCompletedSamples(t *testing.T) {
	spec, options := makeSpec(t)
	key := "x"
	spec.Scenarios[0].Steps = []Step{{Repeat: &Repeat{Count: 3, Steps: []Step{{Key: &key, Measure: "op"}, {Shot: &Shot{AllowBlank: true, Name: "missing"}}}}}}
	d := &measuredDriver{fakeDriver: newFake(), rss: []uint64{100, 120}}
	result := Run(context.Background(), spec, spec.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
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
	scenario := Scenario{Name: "case", Expect: &Expect{RSSGrowth: &RSSGrowth{After: "op", AtMost: 1.5}}}
	for _, tc := range []struct {
		first, last uint64
		fails       bool
	}{{100, 150, false}, {100, 151, true}, {0, 0, false}, {0, 1, true}} {
		traces := []Trace{{Measurement: &Measurement{Name: "case.op", RSS: tc.first}}, {Measurement: &Measurement{Name: "case.op", RSS: tc.last}}}
		if (checkGrowth(scenario, traces) != nil) != tc.fails {
			t.Fatal(tc)
		}
	}
}

func TestRepeatAndExpectationValidation(t *testing.T) {
	for _, body := range []string{
		"repeat: {count: 1000, steps: [{repeat: {count: 1000, steps: [{key: x}]}}]}",
		"repeat: {count: 2, steps: [{key: x, measure: op}, {key: r, measure: op}]}",
		"click: [1, 1], times: 0",
		"click: [1, 1], times: 3",
	} {
		source := strings.Replace(minimalSpec, "shot: initial", "{"+body+"}", 1)
		if _, err := Parse("bounds.kago.yaml", []byte(source)); err == nil {
			t.Fatal(body)
		}
	}
	spec, err := Parse("case.kago.yaml", []byte(minimalSpec))
	if err != nil {
		t.Fatal(err)
	}
	key := "x"
	disabled := false
	spec.Scenarios[0].Steps = []Step{{Repeat: &Repeat{Count: 2, Steps: []Step{{Key: &key, Measure: "op"}}}}}
	spec.Scenarios[0].Expect = &Expect{RSSGrowth: &RSSGrowth{After: "missing", AtMost: 1.5}}
	if err := spec.validate(); err == nil {
		t.Fatal("unrepeated measurement accepted")
	}
	for _, ratio := range []string{"0", ".inf"} {
		source := strings.Replace(minimalSpec, "  - name: test\n", "  - name: test\n    expect: {rss_growth: {after: op, at_most: "+ratio+"}}\n", 1)
		source = strings.Replace(source, "shot: initial", "repeat: {count: 2, steps: [{key: x, measure: op}]}", 1)
		if _, err := Parse("growth.kago.yaml", []byte(source)); err == nil {
			t.Fatal(ratio, err)
		}
	}
	spec.Scenarios[0].Expect = nil
	spec.Scenarios[0].Stable = &Stability{AfterInput: &disabled}
	if err := spec.validate(); err == nil {
		t.Fatal("disabled scenario settling accepted")
	}
	spec.Scenarios[0].Steps[0].Repeat.Steps[0].AfterInput = new(true)
	if err := spec.validate(); err != nil {
		t.Fatal("step override rejected", err)
	}
}

func TestNestedRepeatOrder(t *testing.T) {
	spec, options := makeSpec(t)
	outer, inner := "x", "r"
	spec.Scenarios[0].Steps = []Step{{Repeat: &Repeat{Count: 2, Steps: []Step{{Key: &outer}, {Repeat: &Repeat{Count: 2, Steps: []Step{{Key: &inner}}}}}}}}
	result := runFake(t, spec, options, newFake())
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

func (d *changingDriver) Input(ctx context.Context, in driver.Input) error {
	if err := d.measuredDriver.Input(ctx, in); err != nil {
		return err
	}
	d.active = true
	if err := os.WriteFile(d.signal, []byte("busy"), 0600); err != nil {
		return err
	}
	time.AfterFunc(25*time.Millisecond, func() {
		d.writes <- os.WriteFile(d.signal, []byte("idle"), 0600)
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

func TestMeasuredFollowingWait(t *testing.T) {
	for _, kind := range []string{"ready", "stable", "screen", "default", "for", "timeout"} {
		t.Run(kind, func(t *testing.T) {
			spec, options := makeSpec(t)
			file := filepath.Join(t.TempDir(), "ready")
			spec.App.Ready = &Signal{File: file, Value: "idle", Duration: dur("10ms"), Timeout: dur("1s")}
			if err := os.WriteFile(file, []byte("idle"), 0600); err != nil {
				t.Fatal(err)
			}
			spec.Stable = Stability{Quiet: dur("10ms"), Timeout: dur("60ms")}
			key := "a"
			steps := []Step{{Key: &key, Measure: "animation"}}
			waits := map[string]*Wait{
				"ready": {Ready: true}, "timeout": {Ready: true, Timeout: dur("5ms")},
				"stable": {Stable: dur("10ms"), Timeout: dur("60ms"), Masks: [][]int{{0, 0, 8, 8}}},
				"screen": {Screen: "target", Masks: [][]int{{0, 0, 8, 8}}},
				"for":    {For: dur("1ms")},
			}
			if w := waits[kind]; w != nil {
				steps = append(steps, Step{Wait: w})
			}
			spec.Scenarios[0].Steps = steps
			if kind == "screen" {
				path := filepath.Join(filepath.Dir(spec.Path), "__screens__", "test-8x8", "test", "target.png")
				if err := savePNG(path, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
					t.Fatal(err)
				}
			}
			d := &changingDriver{measuredDriver: &measuredDriver{fakeDriver: newFake(), rss: []uint64{100}}, signal: file, writes: make(chan error, 1)}
			result := Run(context.Background(), spec, spec.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
			if err := <-d.writes; err != nil {
				t.Fatal(err)
			}
			failed := kind != "ready"
			if (result.Error != "") != failed {
				t.Fatal(result.Error)
			}
			if failed {
				if (kind == "stable" || kind == "screen") && !strings.Contains(result.Error, "no visible change after input") {
					t.Fatal(result.Error)
				}
				if result.Steps[0].Measurement != nil {
					t.Fatal("failed completion exported a sample")
				}
				return
			}
			if len(result.Steps) != 2 || result.Steps[0].Measurement == nil || result.Steps[1].Reason == "" {
				t.Fatal("missing measurement or wait trace", result)
			}
			if m := result.Steps[0].Measurement; m.Duration < 25*time.Millisecond || result.Steps[1].WaitDuration+result.Steps[0].InputDuration-m.Duration < 10*time.Millisecond {
				t.Fatal("ready endpoint includes hold or precedes signal", m)
			}
			if result.Steps[0].WaitDuration != 0 || result.Steps[1].WaitDuration == 0 {
				t.Fatal("wait was duplicated or unrecorded")
			}
		})
	}
}

func TestFollowingWaitAcrossRepeats(t *testing.T) {
	spec, options := makeSpec(t)
	key := "x"
	spec.Stable.Timeout = dur("1s")
	spec.Scenarios[0].Stable = &Stability{Quiet: dur("1ms"), Timeout: dur("1s")}
	spec.Scenarios[0].Steps = []Step{
		{Repeat: &Repeat{Count: 2, Steps: []Step{
			{Repeat: &Repeat{Count: 1, Steps: []Step{{Key: &key, Measure: "op", AfterInput: new(false)}}}},
			{Wait: &Wait{Stable: dur("2ms"), Timeout: dur("1s")}},
		}}},
	}
	if err := spec.validate(); err != nil {
		t.Fatal(err)
	}
	d := &measuredDriver{fakeDriver: newFake(), rss: []uint64{100}}
	result := Run(context.Background(), spec, spec.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
	if result.Error != "" || len(result.Steps) != 4 || d.calls != 3 {
		t.Fatal("repeat completion lost", result, d.calls)
	}
	for _, i := range []int{0, 2} {
		if result.Steps[i].Measurement == nil || result.Steps[i+1].Reason != "stable" {
			t.Fatal("wrong pairing", result.Steps)
		}
	}
}

type delayedScreenDriver struct {
	*measuredDriver
	painted atomic.Bool
}

func (d *delayedScreenDriver) Input(context.Context, driver.Input) error {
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
	spec, options := makeSpec(t)
	key := "d"
	spec.Scenarios[0].Steps = []Step{{Key: &key, Measure: "paint"}, {Wait: &Wait{Screen: "target", Timeout: dur("1s")}}}
	d := &delayedScreenDriver{measuredDriver: &measuredDriver{fakeDriver: newFake(), rss: []uint64{100}}}
	d.painted.Store(true)
	target, err := d.Capture(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	d.painted.Store(false)
	if err := savePNG(filepath.Join(filepath.Dir(spec.Path), "__screens__", "test-8x8", "test", "target.png"), target); err != nil {
		t.Fatal(err)
	}
	// One differing pixel must prevent the approved screen from matching early.
	spec.Compare.Percent = new(float64(0))
	result := Run(context.Background(), spec, spec.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
	if result.Error != "" || len(result.Steps) != 2 || result.Steps[0].Measurement == nil {
		t.Fatal(result)
	}
	if m := result.Steps[0].Measurement; m.Duration < 25*time.Millisecond {
		t.Fatal("screen completion preceded the matching frame", m)
	}
	if result.Steps[1].Reason != "approved image" || !d.painted.Load() {
		t.Fatal("screen wait omitted", result)
	}
}

func TestNoVisibleChangeRejectsSample(t *testing.T) {
	for _, masked := range []bool{false, true} {
		t.Run(fmt.Sprint(masked), func(t *testing.T) {
			spec, options := makeSpec(t)
			red, noop := "red", "x"
			spec.Scenarios[0].Steps = []Step{{Key: &red, Measure: "good"}, {Key: &noop, Measure: "unobserved"}}
			if masked {
				spec.Scenarios[0].Steps[1].Key = &red
				spec.Scenarios[0].Steps = append(spec.Scenarios[0].Steps, Step{Wait: &Wait{Stable: dur("1ms"), Timeout: dur("1s"), Masks: [][]int{{0, 0, 8, 8}}}})
			}
			result := runFake(t, spec, options, newFake())
			if !result.Execution || !strings.Contains(result.Error, "KGO4002") || !strings.Contains(result.Error, `measure "test.unobserved": no visible change after input`) {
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
	result := Result{Steps: []Trace{{Measurement: &Measurement{Name: "test.zero", Duration: 0}}, {Measurement: &Measurement{Name: "test.zero", Duration: time.Second}}}}
	if err := WriteMetrics(filepath.Join(t.TempDir(), "metrics.json"), []Result{result}); err == nil {
		t.Fatal("zero sample hidden by positive median")
	}
}

func TestMeasuredReadyRejectsUnchangedSignal(t *testing.T) {
	spec, options := makeSpec(t)
	file := filepath.Join(t.TempDir(), "ready")
	if err := os.WriteFile(file, []byte("idle"), 0600); err != nil {
		t.Fatal(err)
	}
	spec.App.Ready = &Signal{File: file, Value: "idle", Duration: dur("10ms"), Timeout: dur("1s")}
	key := "x"
	spec.Scenarios[0].Steps = []Step{{Key: &key, Measure: "unchanged"}, {Wait: &Wait{Ready: true}}}
	result := runFake(t, spec, options, newFake())
	if !strings.Contains(result.Error, `KGO4002: measure "test.unchanged": no signal change after input`) || result.Steps[0].Measurement != nil {
		t.Fatal("stale ready signal exported as a duration", result)
	}
}

func TestMeasurementWindowSelection(t *testing.T) {
	key := "x"
	for _, windows := range [][2]string{{"", "subject"}, {"active", "active"}, {"active", ""}, {"", "active"}} {
		steps := []Step{{Key: &key, Window: windows[0], Measure: "input"}, {Wait: &Wait{Stable: dur("1ms")}, Window: windows[1]}}
		err := validateMeasurementWaits(steps, settlingOf(Stability{}))
		wantError := (windows[0] == "active") != (windows[1] == "active")
		if (err != nil) != wantError {
			t.Fatalf("windows %v: %v", windows, err)
		}
	}
}
