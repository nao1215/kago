package engine

import (
	"context"
	"image"
	"image/color"
	"path/filepath"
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
			suite.Scenarios[0].Steps = []spec.Step{{Shot: &spec.Shot{Name: "before"}}, {Key: &key}, {Shot: &spec.Shot{Name: "after"}}}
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
