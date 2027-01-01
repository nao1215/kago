package engine

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

func runDevice(t *testing.T, suite *spec.Spec, options Options, device driver.Driver) result.Result {
	t.Helper()
	return Run(t.Context(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) {
		return device, nil
	}, options)
}

type sizedApp struct {
	*fakeDriver
	events   []string
	size     [2]int
	refuse   bool
	deadline time.Duration
}

func (d *sizedApp) Launch(ctx context.Context, app driver.App) error {
	d.size = [2]int{8, 8}
	d.frame = painted(color.RGBA{A: 255})
	return d.fakeDriver.Launch(ctx, app)
}

func (d *sizedApp) AwaitInputRead(context.Context) error {
	d.events = append(d.events, "read")
	return nil
}

func (d *sizedApp) Resize(ctx context.Context, width, height int) error {
	d.events = append(d.events, fmt.Sprintf("resize %dx%d", width, height))
	end, _ := ctx.Deadline()
	d.deadline = time.Until(end)
	if d.refuse {
		return &gui.SizeError{Requested: [2]int{width, height}, Observed: d.size, Minimum: d.size, Hint: "WM_NORMAL_HINTS"}
	}
	d.size = [2]int{width, height}
	return d.fakeDriver.Resize(ctx, width, height)
}

func (d *sizedApp) Input(ctx context.Context, input gui.Input) error {
	d.events = append(d.events, input.Text)
	if input.Text == "replace" {
		// A new subject fitted to the last successful request.
		return d.fakeDriver.Resize(ctx, d.size[0], d.size[1])
	}
	return d.fakeDriver.Input(ctx, input)
}

func (d *sizedApp) Capture(ctx context.Context) (*image.RGBA, error) {
	if driver.WaitsForWindow(ctx) && !driver.WantsWitness(ctx) {
		d.events = append(d.events, "settle")
	}
	return d.fakeDriver.Capture(ctx)
}

func TestResizeOrderAndReplacement(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	suite.App.Timeout = dur("2s")
	suite.Settling.AfterInput = new(false)
	suite.Scenarios[0].Steps = []spec.Step{
		{Remember: &spec.Remember{Name: "initial"}},
		{Key: new("x")}, {Resize: []int{6, 5}}, {Key: new("replace")},
		{Shot: &spec.Shot{Name: "small"}}, {Restart: &spec.Restart{}}, {SameAs: "initial"},
	}
	d := &sizedApp{fakeDriver: newFake()}
	res := runDevice(t, suite, options, d)
	if res.Error != "" || res.SnapshotsUpdated != 1 || res.Steps[2].WaitDuration < time.Millisecond {
		t.Fatalf("resize: %+v", res)
	}
	i := slices.Index(d.events, "x")
	if i < 0 || i+5 > len(d.events) || !slices.Equal(d.events[i:i+5], []string{"x", "read", "resize 6x5", "settle", "settle"}) || d.deadline <= time.Second || d.deadline > 2*time.Second {
		t.Fatalf("calls %v, resize timeout %s", d.events, d.deadline)
	}
	for _, root := range []string{filepath.Dir(suite.Path), options.Artifacts} {
		path := filepath.Join(root, "__screens__", "test-8x8", "test", "small.png")
		img, err := loadPNG(path)
		if err != nil || img.Rect.Size() != image.Pt(6, 5) {
			t.Fatalf("small shot under launch size: %v, %v", img, err)
		}
	}
}

func TestResizeRefusalAndUnexpectedSize(t *testing.T) {
	for _, refuse := range []bool{true, false} {
		suite, options := makeSpec(t)
		options.Update = true
		suite.Scenarios[0].Steps = []spec.Step{{Resize: []int{5, 4}}, {Key: new("red")}, {Shot: &spec.Shot{Name: "small"}}}
		d := &sizedApp{fakeDriver: newFake(), refuse: refuse}
		r := runDevice(t, suite, options, d)
		if r.Code != "KGO4005" || !strings.Contains(r.Error, "5x4") || !strings.Contains(r.Error, "8x8") || r.SnapshotsUpdated != 0 {
			t.Fatal(r)
		}
		if refuse && len(r.Steps) != 1 || !refuse && len(r.Steps) != 3 {
			t.Fatal(r.Steps)
		}
	}
}

type idleResize struct{ *fencedBusyApp }

func (d *idleResize) Resize(ctx context.Context, width, height int) error {
	state, err := os.ReadFile(d.ready)
	if err != nil {
		return err
	}
	if string(state) != "idle" || d.fences != 1 {
		return fmt.Errorf("resize with state %q after %d fences", state, d.fences)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.fakeDriver.Resize(ctx, width, height)
}

func TestResizeWaitsForIdleAfterInputRead(t *testing.T) {
	suite, options := readySpec(t, "load")
	suite.Scenarios[0].Steps[0].AfterInput = new(false)
	suite.Scenarios[0].Steps[1] = spec.Step{Resize: []int{5, 4}}
	d := &idleResize{&fencedBusyApp{busyApp: &busyApp{fakeDriver: newFake(), work: 50 * time.Millisecond, idle: true}}}
	if r := runDevice(t, suite, options, d); r.Error != "" || d.frame.Rect.Size() != image.Pt(5, 4) {
		t.Fatal(r)
	}
}

// fixedApp acknowledges the request but has restored the launch size by
// the time kago sees the first settled frame.
type fixedApp struct{ *fakeDriver }

func (d *fixedApp) Resize(context.Context, int, int) error { return nil }

func TestResizeMustHoldThroughSettling(t *testing.T) {
	suite, options := makeSpec(t)
	suite.Scenarios[0].Steps = []spec.Step{{Resize: []int{4, 4}}}
	r := runDevice(t, suite, options, &fixedApp{newFake()})
	if r.Code != "KGO4005" || !strings.Contains(r.Error, "4x4") || !strings.Contains(r.Error, "8x8") {
		t.Fatal(r)
	}
}
