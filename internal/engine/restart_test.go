package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/spec"
)

// restartingApp records each launch and whether the quit file was there.
type restartingApp struct {
	*fakeDriver
	launches    int
	quitAtStart []bool
}

func (r *restartingApp) Launch(ctx context.Context, a driver.App) error {
	r.launches++
	_, err := os.Stat(filepath.Join(a.Dir, "quit"))
	r.quitAtStart = append(r.quitAtStart, err == nil)
	return r.fakeDriver.Launch(ctx, a)
}

// Stop reports an application that exited on the quit file.
func (r *restartingApp) Stop(context.Context, time.Duration) (driver.Exit, error) {
	return driver.Exit{}, nil
}

// TestRestartStartsTheApplicationAgain checks that restart ends the
// application through app.quit and launches it again in the same workdir,
// without the quit file the first run's end created.
func TestRestartStartsTheApplicationAgain(t *testing.T) {
	suite, options := makeSpec(t)
	options.Update = true
	suite.App.Quit = &spec.Quit{File: "quit", Timeout: dur("1s")}
	suite.Scenarios[0].Steps = append([]spec.Step{{Restart: &spec.Restart{}}}, suite.Scenarios[0].Steps...)
	device := &restartingApp{fakeDriver: newFake()}
	r := Run(context.Background(), suite, suite.Scenarios[0], func(context.Context, int, int) (driver.Driver, error) { return device, nil }, options)
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	if device.launches != 2 || device.quitAtStart[1] {
		t.Fatalf("launches %d, quit file at each start %v: want two launches, the second without the quit file", device.launches, device.quitAtStart)
	}
	if r.Steps[0].Reason != "restart" {
		t.Fatalf("restart step reason %q", r.Steps[0].Reason)
	}
}
