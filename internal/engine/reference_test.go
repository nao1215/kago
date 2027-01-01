package engine

import (
	"context"
	"image"
	"image/color"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/frame/frametest"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

// pixelApp changes a single pixel on each input, leaving past captures intact.
type pixelApp struct {
	*witnessDriver
	at    image.Point
	value byte
}

func (p *pixelApp) Input(context.Context, gui.Input) error {
	next := image.NewRGBA(p.frame.Bounds())
	copy(next.Pix, p.frame.Pix)
	next.SetRGBA(p.at.X, p.at.Y, color.RGBA{G: p.value, A: 255})
	p.frame = next
	return nil
}

func pixels(at image.Point, value byte) *pixelApp {
	return &pixelApp{witnessDriver: &witnessDriver{fakeDriver: newFake()}, at: at, value: value}
}

func checkMismatch(t *testing.T, options Options, r result.Result) {
	t.Helper()
	if r.Error == "" || r.Execution || r.Code != "" {
		t.Fatalf("expected assertion failure, got %+v", r)
	}
	step := r.Steps[len(r.Steps)-1]
	if step.Step.SameAs == "" || step.Approved != "" {
		t.Fatal(step)
	}
	for _, name := range []string{step.Reference, step.Actual, step.Diff} {
		if _, err := loadPNG(filepath.Join(options.Artifacts, name)); err != nil {
			t.Fatal(name, err)
		}
	}
}

func TestSameAsThresholdsAndEvidence(t *testing.T) {
	for _, update := range []bool{false, true} {
		for _, test := range []struct {
			channel int
			percent float64
			pass    bool
		}{{10, 0, true}, {9, 1.5625, true}, {9, 1.5624, false}, {0, 0, false}} {
			suite, options := makeSpec(t)
			options.Update = update
			suite.Threshold = spec.Threshold{Channel: &test.channel, Percent: new(100.0)}
			ref := &spec.Remember{Name: "list", Threshold: spec.Threshold{Percent: &test.percent}}
			suite.Scenarios[0].Steps = []spec.Step{{Remember: ref}, {Key: new("x")}, {SameAs: "list"}}
			d := pixels(image.Pt(1, 2), 10)
			r := runDevice(t, suite, options, d)
			if d.checked != 2 || r.SnapshotsUpdated != 0 || (r.Error == "") != test.pass {
				t.Fatal(test, d.checked, r)
			}
			if !test.pass {
				checkMismatch(t, options, r)
				step := r.Steps[2]
				if step.ChangedPercent == nil || *step.ChangedPercent != 1.5625 || step.ThresholdPercent == nil || *step.ThresholdPercent != test.percent || !strings.Contains(r.Error, "% changed exceeds") {
					t.Fatal(step)
				}
			}
			for _, dir := range []string{filepath.Dir(suite.Path), options.Artifacts} {
				if _, err := os.Stat(filepath.Join(dir, "__screens__")); !os.IsNotExist(err) {
					t.Fatalf("unexpected approval directory: %v", err)
				}
			}
		}
	}
}

func TestSameAsUsesActualShot(t *testing.T) {
	suite, options := makeSpec(t)
	options.KeepShots = true
	// Both 0 and 20 pass against the approved value 10, but differ from each other.
	old := newFake().frame
	old.SetRGBA(1, 2, color.RGBA{G: 10, A: 255})
	if err := savePNG(filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test", "list.png"), old); err != nil {
		t.Fatal(err)
	}
	suite.Scenarios[0].Steps = []spec.Step{
		{Shot: &spec.Shot{Name: "list", Threshold: spec.Threshold{Channel: new(10), Percent: new(0.0)}}},
		{Key: new("x")}, {SameAs: "list"},
	}
	r := runDevice(t, suite, options, pixels(image.Pt(1, 2), 20))
	checkMismatch(t, options, r)
	for _, path := range []string{r.Steps[0].Actual, r.Steps[2].Reference} {
		got, err := loadPNG(filepath.Join(options.Artifacts, path))
		if err != nil || got.RGBAAt(1, 2).G != 0 {
			t.Fatalf("reference or kept shot was lost: %v, %v", got, err)
		}
	}
}

func TestSameAsResizedScaleAndMasks(t *testing.T) {
	for _, scale := range []driver.Scale{125, 200} {
		for _, masked := range []bool{true, false} {
			suite, options := makeSpec(t)
			options.Update = true
			ref := &spec.Remember{Name: "small", Masks: rects([]int{2, 2, 1, 1}), Threshold: spec.Threshold{Channel: new(0), Percent: new(0.0)}}
			suite.Scenarios[0].Steps = []spec.Step{{Resize: []int{6, 5}}, {Remember: ref}, {Key: new("x")}, {SameAs: "small"}}
			edge := 4
			if scale == 200 {
				edge = 6
			}
			x := edge
			if masked {
				x--
			}
			d := pixels(image.Pt(x, edge-1), 255)
			d.scale = scale
			r := runDevice(t, suite, options, d)
			if (r.Error == "") != masked || d.frame.Rect.Size() != image.Pt(scale.Length(6), scale.Length(5)) {
				t.Fatal(scale, masked, r)
			}
			if !masked {
				checkMismatch(t, options, r)
			}
		}
	}
}

func TestReferencesAcrossRepeats(t *testing.T) {
	suite, options := makeSpec(t)
	repeated := &spec.Repeat{Count: 2, Steps: []spec.Step{{Remember: &spec.Remember{Name: "list"}}, {SameAs: "list"}, {Key: new("red")}}}
	steps := []spec.Step{{Remember: &spec.Remember{Name: "unused"}}, {Repeat: repeated}, {SameAs: "list"}}
	suite.Scenarios[0].Steps = steps
	if got := lastReferences(spec.ExpandRepeats(steps)); !maps.Equal(got, map[int]int{1: 2, 4: 7}) {
		t.Fatal(got)
	}
	if r := runFake(t, suite, options, newFake()); r.Error != "" {
		t.Fatal(r.Error)
	}
}

func TestSameAsDimensionsAndBlank(t *testing.T) {
	suite, options := makeSpec(t)
	ref := &spec.Remember{Name: "start"}
	suite.Scenarios[0].Steps = []spec.Step{{Remember: ref}, {Resize: []int{5, 4}}, {SameAs: "start"}}
	r := runFake(t, suite, options, newFake())
	checkMismatch(t, options, r)
	if !strings.Contains(r.Error, "reference size 8x8 differs from captured size 5x4") {
		t.Fatal(r.Error)
	}
	suite.Scenarios[0].Steps = []spec.Step{{Remember: ref}, {SameAs: "start"}}
	for _, allow := range []bool{false, true} {
		ref.AllowBlank = allow
		f := newFake()
		f.frame = frametest.Solid(8, 8, color.RGBA{A: 255})
		suite.Settling.Timeout = dur("50ms")
		r := runFake(t, suite, options, f)
		if allow && r.Error != "" || !allow && (r.Code != "KGO4003" || !strings.Contains(r.Error, "remember start")) {
			t.Fatal(r)
		}
	}
}

func TestReferencesWaitForIdle(t *testing.T) {
	suite, options := readySpec(t, "load")
	suite.Scenarios[0].Steps = []spec.Step{
		{Key: new("load"), AfterInput: new(false)},
		{Remember: &spec.Remember{Name: "after"}},
		{Key: new("load"), AfterInput: new(false)},
		{SameAs: "after"},
	}
	device := &fencedBusyApp{busyApp: &busyApp{fakeDriver: newFake(), work: 40 * time.Millisecond, idle: true}}
	r := runDevice(t, suite, options, device)
	if r.Error != "" || device.fences != 2 || r.Steps[1].Reason != "app.idle" || r.Steps[3].Reason != "app.idle" {
		t.Fatal(r)
	}
}

func TestReferencesUseStepWindow(t *testing.T) {
	suite, options := makeSpec(t)
	suite.Scenarios[0].Steps = []spec.Step{
		{Remember: &spec.Remember{Name: "dialog"}, Window: gui.Active},
		{SameAs: "dialog", Window: gui.Active},
		{SameAs: "dialog"},
	}
	device := &selectingDriver{fakeDriver: newFake()}
	r := runDevice(t, suite, options, device)
	checkMismatch(t, options, r)
	if len(r.Steps) != 3 || r.Steps[1].Error != "" {
		t.Fatal(r)
	}
}

func TestRememberDoesNotConsumeObsoleteApproval(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	if r := runFake(t, suite, options, newFake()); r.Error != "" {
		t.Fatal(r.Error)
	}
	options.Update = false
	suite.Scenarios[0].Steps = []spec.Step{{Remember: &spec.Remember{Name: "initial"}}, {SameAs: "initial"}}
	if r := runFake(t, suite, options, newFake()); !strings.Contains(r.Error, "extra baseline") {
		t.Fatal(r)
	}
}
