//go:build unix

package process

import (
	"context"
	"os"
	"testing"
	"time"
)

// Ended reports the launched process's own exit when it ended before Stop
// signaled, and the signals Stop sent otherwise.
func TestEnded(t *testing.T) {
	for script, want := range map[string]struct {
		signals string
		code    int
		crash   string
	}{
		"exit 3":        {code: 3},
		"kill -SEGV $$": {crash: "SIGSEGV"},
		"exec sleep 60": {signals: "SIGTERM"},
	} {
		child, err := Start(context.Background(), "sh", []string{"-c", script}, os.Environ(), "", NewLog())
		if err != nil {
			t.Fatal(err)
		}
		if script != "exec sleep 60" {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			child.AwaitExit(ctx)
			cancel()
		}
		terminated, killed, err := child.Stop()
		if err != nil {
			t.Fatal(err)
		}
		signals, code, crash := child.Ended(terminated, killed)
		if signals != want.signals || code != want.code || crash != want.crash {
			t.Errorf("%s: Ended = %q, %d, %q; want %+v", script, signals, code, crash, want)
		}
	}
}
