package engine

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/spec"
)

// lateReaction shows a dark frame, and after late from its first input a
// light one, as an application that reacts to the input late.
type lateReaction struct {
	*fakeDriver
	late  time.Duration
	mu    sync.Mutex
	light bool
}

func (d *lateReaction) Input(context.Context, gui.Input) error {
	time.AfterFunc(d.late, func() {
		d.mu.Lock()
		d.light = true
		d.mu.Unlock()
		select {
		case d.changes <- struct{}{}:
		default:
		}
	})
	return nil
}

func (d *lateReaction) Capture(context.Context) (*image.RGBA, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return reactionFrame(d.light), nil
}

// reactionFrame is lateReaction's frame before or after its reaction.
func reactionFrame(light bool) *image.RGBA {
	shade := uint8(20)
	if light {
		shade = 230
	}
	img := painted(color.RGBA{R: shade, G: shade, B: shade, A: 255})
	img.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	return img
}

// TestShotWaitsForALateReactionToInput checks that a subject shot after an
// input waits, within the input's settling timeout, for an application that
// shows its reaction after the quiet interval: on CI a Swing and a Qt
// application selected their text 600 ms after ctrl-a, past a 400 ms quiet
// interval. An application that never reacts still fails the shot as a
// possible stale frame, within that timeout.
func TestShotWaitsForALateReactionToInput(t *testing.T) {
	for _, test := range []struct {
		name string
		late time.Duration
		code string
	}{
		{"reacts late", 400 * time.Millisecond, ""},
		{"never reacts", time.Hour, "KGO1001"},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := makeSpec(t)
			suite.Settling = spec.Settling{StableFor: dur("100ms"), Timeout: dur("1s")}
			key := "x"
			suite.Scenarios[0].Steps = []spec.Step{{Shot: &spec.Shot{Name: "before"}}, {Key: &key}, {Shot: &spec.Shot{Name: "after"}}, {SameAs: "after"}}
			d := &lateReaction{fakeDriver: newFake(), late: test.late}
			approved := filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test")
			for name, light := range map[string]bool{"before": false, "after": true} {
				if err := savePNG(filepath.Join(approved, name+".png"), reactionFrame(light)); err != nil {
					t.Fatal(err)
				}
			}
			start := time.Now()
			res := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
			elapsed := time.Since(start)
			if test.code == "" && res.Error != "" {
				t.Fatalf("the shot did not wait for the late reaction: %s", res.Error)
			}
			if test.code != "" && (res.Code != test.code || elapsed > 3*time.Second) {
				t.Fatalf("code %q after %s, want %s within the settling timeout: %s", res.Code, elapsed, test.code, res.Error)
			}
		})
	}
}

// timingOutCapture never reacts to its input, and 300 ms after the input
// its captures fail with a timeout of their own, before the input's settling
// timeout ends.
type timingOutCapture struct {
	*fakeDriver
	mu      sync.Mutex
	failing bool
}

func (d *timingOutCapture) Input(context.Context, gui.Input) error {
	time.AfterFunc(300*time.Millisecond, func() {
		d.mu.Lock()
		d.failing = true
		d.mu.Unlock()
		select {
		case d.changes <- struct{}{}:
		default:
		}
	})
	return nil
}

func (d *timingOutCapture) Capture(context.Context) (*image.RGBA, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failing {
		return nil, fmt.Errorf("capture: %w", context.DeadlineExceeded)
	}
	return reactionFrame(false), nil
}

// TestLateReactionWaitReportsOtherTimeouts checks that a capture that times
// out while the shot waits for a late reaction fails the scenario with that
// error, rather than passing for an application that did not react.
func TestLateReactionWaitReportsOtherTimeouts(t *testing.T) {
	suite, options := makeSpec(t)
	suite.Settling = spec.Settling{StableFor: dur("100ms"), Timeout: dur("2s")}
	key := "x"
	suite.Scenarios[0].Steps = []spec.Step{{Shot: &spec.Shot{Name: "before"}}, {Key: &key}, {Shot: &spec.Shot{Name: "after"}}}
	approved := filepath.Join(filepath.Dir(suite.Path), "__screens__", "test-8x8", "test")
	for name, light := range map[string]bool{"before": false, "after": true} {
		if err := savePNG(filepath.Join(approved, name+".png"), reactionFrame(light)); err != nil {
			t.Fatal(err)
		}
	}
	d := &timingOutCapture{fakeDriver: newFake()}
	res := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return d, nil }, options)
	// The step fails with the capture's timeout, an execution error, and not
	// with the comparison of the frame from before the timeout.
	if res.Code != "KGO4002" || strings.Contains(res.Error, "changed exceeds") || !strings.Contains(res.Error, "capture: context deadline exceeded") {
		t.Fatalf("code %q: %s; want the capture's timeout", res.Code, res.Error)
	}
}
