//go:build linux

package linuxhost

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/process"
)

// start runs a shell script in a process group Stop owns.
func start(t *testing.T, script string) *process.Child {
	t.Helper()
	child, err := process.Start(context.Background(), "sh", []string{"-c", script}, os.Environ(), "", process.NewLog(), OwnedProcess())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, _, err := child.Stop(); err != nil {
			t.Error(err)
		}
	})
	return child
}

func TestGone(t *testing.T) {
	if Gone(nil) {
		t.Fatal("a missing application counts as gone")
	}
	app := start(t, "exit 0")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !app.AwaitExit(ctx) || !Gone(app) {
		t.Fatal("an exited application is not gone")
	}
}
