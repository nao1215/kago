//go:build linux

package linux

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/nao1215/kago/internal/process"
)

func TestCard32s(t *testing.T) {
	value := make([]byte, 9)
	xgb.Put32(value, 7)
	xgb.Put32(value[4:], 0xffffffff)
	if got := card32s(value); len(got) != 2 || got[0] != 7 || got[1] != 0xffffffff {
		t.Fatalf("card32s = %v", got)
	}
	if got := card32s(nil); len(got) != 0 {
		t.Fatalf("card32s(nil) = %v", got)
	}
}

// TestStopFollowsTheApplicationALauncherLeft proves Stop waits for, signals
// and reports the processes a launcher left in its group after it exited: the
// grace covers them, and a signal sent to them is reported.
func TestStopFollowsTheApplicationALauncherLeft(t *testing.T) {
	for _, test := range []struct {
		name, application, signal string
		exits                     bool
	}{
		{name: "exits within the grace", application: "sleep 0.3; touch exited", exits: true},
		{name: "ends on SIGTERM", application: "exec sleep 30", signal: "SIGTERM"},
		{name: "ignores SIGTERM", application: "trap '' TERM; while :; do sleep 0.05; done", signal: "SIGTERM, then SIGKILL"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			// The launcher starts the application in its process group and exits.
			child, err := process.Start(context.Background(), "sh", []string{"-c", "sh -c \"$0\" >/dev/null 2>&1 & exit 0", test.application}, os.Environ(), dir, process.NewLog(), ownedProcess())
			if err != nil {
				t.Fatal(err)
			}
			<-child.Done()
			s := &session{app: child}
			exit, err := s.Stop(context.Background(), 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if exit.Signal != test.signal {
				t.Fatalf("signal %q, want %q", exit.Signal, test.signal)
			}
			if _, err := os.Stat(filepath.Join(dir, "exited")); (err == nil) != test.exits {
				t.Fatalf("application finished its work: %v, want %t", err, test.exits)
			}
			if err := syscall.Kill(-child.PID(), 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("process group survived Stop: %v", err)
			}
		})
	}
}
