//go:build e2e && (linux || windows || darwin)

package integration

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// startSession starts a driver with start at 320x240 and launches the test
// client with env; the session closes when the test ends.
func startSession(t *testing.T, ctx context.Context, start driver.Factory, env map[string]string) driver.Driver {
	t.Helper()
	app := os.Getenv("KAGO_TESTAPP")
	if app == "" {
		t.Fatal("KAGO_TESTAPP must identify the built test application")
	}
	session, err := start(ctx, 320, 240)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := session.Launch(ctx, driver.App{Command: app, Env: env}); err != nil {
		t.Fatal(err)
	}
	return session
}

// checkMemoryGrowth presses l, which makes the test client touch 64 MiB,
// and waits until the session's Memory reports at least 60 MiB more.
func checkMemoryGrowth(t *testing.T, ctx context.Context, session driver.Driver) {
	t.Helper()
	before, err := session.Memory(ctx)
	if err != nil || before == 0 {
		t.Fatalf("memory before %d: %v", before, err)
	}
	input(t, ctx, session, gui.Input{Kind: gui.Key, Text: "l"})
	for {
		after, err := session.Memory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if after >= before+60<<20 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("memory %d after touching 64 MiB, %d before", after, before)
		case <-time.After(50 * time.Millisecond):
		}
	}
}
